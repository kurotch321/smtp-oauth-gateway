package sender

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	confidential "github.com/AzureAD/microsoft-authentication-library-for-go/apps/confidential"
)

// GraphClient sends messages through Microsoft Graph /users/{mbx}/sendMail.
type GraphClient struct {
	httpc         *http.Client
	baseURL       string
	sharedMailbox string
	cca           confidential.Client
	scope         string
	saveToSent    bool
}

type GraphConfig struct {
	TenantID      string
	ClientID      string
	ClientSecret  string
	SharedMailbox string
	BaseURL       string
	SaveToSent    bool
	HTTPTimeout   time.Duration
}

func NewGraphClient(cfg GraphConfig) (*GraphClient, error) {
	if cfg.TenantID == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.SharedMailbox == "" {
		return nil, errors.New("graph: tenant/client/secret/sharedMailbox are required")
	}
	cred, err := confidential.NewCredFromSecret(cfg.ClientSecret)
	if err != nil {
		return nil, fmt.Errorf("graph cred: %w", err)
	}
	authority := "https://login.microsoftonline.com/" + cfg.TenantID
	cca, err := confidential.New(authority, cfg.ClientID, cred)
	if err != nil {
		return nil, fmt.Errorf("graph cca: %w", err)
	}
	timeout := cfg.HTTPTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &GraphClient{
		httpc:         &http.Client{Timeout: timeout},
		baseURL:       strings.TrimRight(cfg.BaseURL, "/"),
		sharedMailbox: cfg.SharedMailbox,
		cca:           cca,
		scope:         "https://graph.microsoft.com/.default",
		saveToSent:    cfg.SaveToSent,
	}, nil
}

// Ping fetches an access token without sending anything.
func (g *GraphClient) Ping(ctx context.Context) error {
	_, err := g.token(ctx)
	return err
}

func (g *GraphClient) token(ctx context.Context) (string, error) {
	res, err := g.cca.AcquireTokenByCredential(ctx, []string{g.scope})
	if err != nil {
		return "", fmt.Errorf("acquire token: %w", err)
	}
	return res.AccessToken, nil
}

// SendRaw relays a raw RFC822 message via Graph. to must contain at least one recipient.
// If the raw message lacks a From header matching fromAddr, ensure it's already been
// added at the SMTP ingress layer (see smtpd.ensureFromHeader).
func (g *GraphClient) SendRaw(ctx context.Context, fromAddr string, to []string, raw []byte) error {
	tok, err := g.token(ctx)
	if err != nil {
		return err
	}
	payload, err := buildSendMailPayload(fromAddr, to, raw, g.saveToSent)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/users/%s/sendMail", g.baseURL, url.PathEscape(g.sharedMailbox))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.httpc.Do(req)
	if err != nil {
		return fmt.Errorf("graph send: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	gErr := &GraphError{
		Status: resp.StatusCode,
		Body:   string(body),
	}
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		gErr.Retryable = true
	}
	return gErr
}

// GraphError reports a non-success response from Graph, including whether it is
// safe to retry.
type GraphError struct {
	Status    int
	Body      string
	Retryable bool
}

func (e *GraphError) Error() string {
	return fmt.Sprintf("graph http %d: %s", e.Status, truncate(e.Body, 512))
}

// IsRetryable helps the worker decide whether to reschedule.
func (e *GraphError) IsRetryable() bool { return e.Retryable }

type sendMailRequest struct {
	Message         graphMessage `json:"message"`
	SaveToSentItems bool         `json:"saveToSentItems"`
}

type graphMessage struct {
	Subject      string           `json:"subject,omitempty"`
	Body         graphBody        `json:"body"`
	From         *graphRecipient  `json:"from,omitempty"`
	Sender       *graphRecipient  `json:"sender,omitempty"`
	ToRecipients []graphRecipient `json:"toRecipients,omitempty"`
	Attachments  []graphAttach    `json:"attachments,omitempty"`
	InternetMessageHeaders []graphHeader `json:"internetMessageHeaders,omitempty"`
}

type graphBody struct {
	ContentType string `json:"contentType"` // "Text" or "HTML"
	Content     string `json:"content"`
}

type graphRecipient struct {
	EmailAddress graphEmail `json:"emailAddress"`
}

type graphEmail struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

type graphAttach struct {
	OdataType    string `json:"@odata.type"`
	Name         string `json:"name"`
	ContentBytes string `json:"contentBytes"`
	ContentType  string `json:"contentType,omitempty"`
}

type graphHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// buildSendMailPayload converts a raw RFC822 message into the Graph sendMail
// JSON format. For MVP it attaches the full RFC822 blob as a .eml attachment
// so the original headers/body/MIME structure is preserved intact, while the
// required subject/toRecipients/from fields are derived from the headers.
func buildSendMailPayload(fromAddr string, to []string, raw []byte, saveToSent bool) ([]byte, error) {
	const attachmentLimit = 3 * 1024 * 1024
	if len(raw) > attachmentLimit {
		return nil, &GraphError{Status: 413, Body: "message exceeds 3MB Graph sendMail limit"}
	}
	msg, _ := mail.ReadMessage(bytes.NewReader(raw))
	subject := ""
	if msg != nil {
		subject = msg.Header.Get("Subject")
	}
	if subject == "" {
		subject = "(no subject)"
	}

	rcpts := make([]graphRecipient, 0, len(to))
	seen := map[string]bool{}
	for _, t := range to {
		if a, err := mail.ParseAddress(t); err == nil {
			if !seen[strings.ToLower(a.Address)] {
				seen[strings.ToLower(a.Address)] = true
				rcpts = append(rcpts, graphRecipient{EmailAddress: graphEmail{Name: a.Name, Address: a.Address}})
			}
		}
	}
	if len(rcpts) == 0 {
		return nil, errors.New("no valid recipients")
	}

	req := sendMailRequest{
		SaveToSentItems: saveToSent,
		Message: graphMessage{
			Subject: subject,
			Body: graphBody{
				ContentType: "Text",
				Content:     "This message was relayed via the HomeLab SMTP-to-OAuth gateway. Original RFC822 source is attached.",
			},
			From:         &graphRecipient{EmailAddress: graphEmail{Address: fromAddr}},
			ToRecipients: rcpts,
			Attachments: []graphAttach{{
				OdataType:    "#microsoft.graph.fileAttachment",
				Name:         "message.eml",
				ContentBytes: base64.StdEncoding.EncodeToString(raw),
				ContentType:  "message/rfc822",
			}},
		},
	}
	return json.Marshal(req)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...(truncated)"
}

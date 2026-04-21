package smtpd

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
)

// CertReloader loads a keypair and hot-reloads it when the underlying files
// change on disk (e.g. cert-manager rotating the mounted Secret).
type CertReloader struct {
	certFile string
	keyFile  string
	current  atomic.Pointer[tls.Certificate]
	log      *slog.Logger
}

func NewCertReloader(certFile, keyFile string, log *slog.Logger) (*CertReloader, error) {
	r := &CertReloader{certFile: certFile, keyFile: keyFile, log: log}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *CertReloader) reload() error {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("load keypair: %w", err)
	}
	r.current.Store(&cert)
	return nil
}

// TLSConfig returns a *tls.Config that fetches the latest certificate.
func (r *CertReloader) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			c := r.current.Load()
			if c == nil {
				return nil, fmt.Errorf("no certificate loaded")
			}
			return c, nil
		},
	}
}

// Watch blocks until ctx is cancelled, reloading whenever the cert or key
// file changes. Runs in a goroutine from the caller.
func (r *CertReloader) Watch(done <-chan struct{}) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	// Watch the directory of each file so we pick up symlink swaps used by
	// Kubernetes Secret mounts.
	dirs := map[string]struct{}{
		filepath.Dir(r.certFile): {},
		filepath.Dir(r.keyFile):  {},
	}
	for d := range dirs {
		if err := w.Add(d); err != nil {
			return fmt.Errorf("watch %s: %w", d, err)
		}
	}
	for {
		select {
		case <-done:
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if err := r.reload(); err != nil {
				r.log.Warn("tls reload failed", "err", err, "event", ev.String())
				continue
			}
			r.log.Info("tls certificate reloaded", "event", ev.String())
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			r.log.Warn("tls watcher error", "err", err)
		}
	}
}

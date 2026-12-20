package main

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meaningforge/metis/app/auth"
	"github.com/meaningforge/metis/app/bootstrap"
	"github.com/meaningforge/metis/app/hosting"
)

// Start a separate private listener only when explicitly configured. A host
// operator controls the shared socket directory and supplies a dedicated key.
func startModelActivationServer(runtime *bootstrap.Runtime) (*http.Server, error) {
	socket := os.Getenv("METIS_ACTIVATION_SOCKET")
	project := os.Getenv("METIS_ACTIVATION_PROJECT")
	key := strings.TrimSpace(os.Getenv("METIS_ACTIVATION_TOKEN"))
	if socket == "" && project == "" && key == "" {
		return nil, nil
	}
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || len(key) < 32 ||
		key == strings.TrimSpace(os.Getenv("METIS_API_KEY")) {
		return nil, errors.New("activation requires an absolute socket path and a separate token of at least 32 characters")
	}
	dir, err := os.Stat(filepath.Dir(socket))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0007 != 0 {
		return nil, errors.New("activation socket directory must already exist and disallow access by others")
	}
	verifier, err := auth.NewStaticAPIKeyVerifier(key)
	if err != nil {
		return nil, err
	}
	handler, err := hosting.NewModelActivationHandler(runtime, project, verifier)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0660); err != nil {
		_ = listener.Close()
		return nil, err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 15 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("private model activation listener stopped", "error", err)
		}
	}()
	return server, nil
}

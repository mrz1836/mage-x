package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDownloadWithRetryHTTPClientTrustsTLSServer verifies that a caller-supplied
// HTTPClient is used for the request, which lets a caller download from a TLS
// server whose certificate the shared default client does not trust.
func TestDownloadWithRetryHTTPClientTrustsTLSServer(t *testing.T) {
	content := []byte("pinned binary bytes")
	sum := sha256.Sum256(content)

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write(content)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	dest := filepath.Join(t.TempDir(), "bin")
	cfg := &DownloadConfig{
		MaxRetries:     0,
		InitialDelay:   time.Millisecond,
		Timeout:        5 * time.Second,
		ChecksumSHA256: hex.EncodeToString(sum[:]),
		HTTPClient:     server.Client(),
	}

	require.NoError(t, DownloadWithRetry(t.Context(), server.URL+"/asset", dest, cfg))

	got, err := os.ReadFile(dest) //nolint:gosec // G304: path is inside the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, content, got)
}

// TestDownloadWithRetryDefaultClientRejectsUntrustedTLS verifies that leaving
// HTTPClient nil keeps the shared client, which refuses the test server's
// self-signed certificate.
func TestDownloadWithRetryDefaultClientRejectsUntrustedTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	dest := filepath.Join(t.TempDir(), "bin")
	cfg := &DownloadConfig{
		MaxRetries:   0,
		InitialDelay: time.Millisecond,
		Timeout:      5 * time.Second,
	}

	err := DownloadWithRetry(t.Context(), server.URL+"/asset", dest, cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "certificate")
}

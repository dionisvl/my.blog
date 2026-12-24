package indexnow

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSend(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"accepted", http.StatusAccepted, false},
		{"ok", http.StatusOK, false},
		{"key refused", http.StatusForbidden, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ = io.ReadAll(r.Body)
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			c := New("abc12345", "example.com", slog.New(slog.DiscardHandler))
			err := c.send(context.Background(), target{endpoint: srv.URL, host: "example.com"}, []string{"/en/post/cards"})

			assert.Equal(t, tt.wantErr, err != nil)
			assert.JSONEq(t, `{"host":"example.com","key":"abc12345","keyLocation":"https://example.com/indexnow.txt",
				"urlList":["https://example.com/en/post/cards"]}`, string(body))
		})
	}
}

func TestNewWithoutKeyIsSilent(t *testing.T) {
	c := New("", "example.com", slog.New(slog.DiscardHandler))
	require.Nil(t, c)
	c.Notify("/en/post/cards")
}

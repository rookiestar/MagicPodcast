package openairesponses

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBeforeAndAfterConnection(t *testing.T) {
	t.Run("refused dial", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := l.Addr().String()
		require.NoError(t, l.Close())
		c, err := NewScoped("test", "org", "project", "http://"+addr)
		require.NoError(t, err)
		_, err = c.Run(context.Background(), fixture(), 128, nil)
		require.EqualError(t, err, "API connection failed before dispatch")
	})
	t.Run("proxy rejects tunnel", func(t *testing.T) {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect {
				t.Error("unexpected request")
			}
			w.WriteHeader(502)
		}))
		defer proxy.Close()
		c, err := NewScoped("test", "org", "project", proxy.URL)
		require.NoError(t, err)
		_, err = c.Run(context.Background(), fixture(), 128, nil)
		require.EqualError(t, err, "API connection failed before dispatch")
	})
	t.Run("disconnected after body", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		}))
		defer server.Close()
		c := New("test")
		tr := server.Client().Transport.(*http.Transport).Clone()
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
		tr.TLSClientConfig.ServerName = "example.com"
		c.http.Transport = tr
		_, err := c.Run(context.Background(), fixture(), 128, nil)
		require.ErrorIs(t, err, ErrTransport)
	})
}

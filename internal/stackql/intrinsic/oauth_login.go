package intrinsic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/stackql-labs/omnisdk/pkg/omnisdk"
	dto "github.com/stackql/stackql/internal/stackql/runtimeconfig"
)

// interactiveOAuthLogin hosts the callback while Omni handles PKCE and token exchange.
func interactiveOAuthLogin(ctx queryContext, auth *dto.AuthCtx) error {
	redirect := auth.OAuthRedirectURI
	if redirect == "" {
		redirect = os.Getenv(auth.OAuthRedirectURIEnvVar)
	}
	if redirect == "" {
		redirect = "http://127.0.0.1:8765/callback"
	}
	uri, err := url.Parse(redirect)
	if err != nil || uri.Scheme != "http" || !net.ParseIP(uri.Hostname()).IsLoopback() ||
		uri.Port() == "" || uri.Port() == "0" || uri.Path == "" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" {
		return errors.New("OAuth redirect URI must be an HTTP loopback address with an explicit port and callback path")
	}
	login, address, err := omnisdk.BeginOAuthLogin(omnisdk.OAuthLoginConfig{
		Auth: omnisdk.Auth{
			TokenURL: auth.GetTokenURL(), Scopes: auth.Scopes,
			ClientID: auth.ClientID, ClientIDEnvVar: auth.ClientIDEnvVar,
			ClientSecret: auth.ClientSecret, ClientSecretEnvVar: auth.ClientSecretEnvVar,
		},
		AuthorizationURL:       auth.OAuthAuthorizationURL,
		AuthorizationURLEnvVar: auth.OAuthAuthorizationURLEnvVar, TokenURLEnvVar: auth.OAuthTokenURLEnvVar,
		RedirectURI: redirect, ScopesEnvVar: auth.OAuthScopesEnvVar,
	})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", uri.Host)
	if err != nil {
		return fmt.Errorf("start OAuth callback listener: %w", err)
	}
	defer listener.Close()
	writer := io.Writer(os.Stderr)
	if output, ok := ctx.(interface{ GetOutErrFile() io.Writer }); ok && output.GetOutErrFile() != nil {
		writer = output.GetOutErrFile()
	}
	if _, err = fmt.Fprintf(writer, "Open this URL to sign in: %s\n", address); err != nil {
		return err
	}

	deadline, cancel := context.WithTimeout(executionContext(ctx), 3*time.Minute)
	defer cancel()
	callback := make(chan url.Values, 1)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != uri.Path {
			http.NotFound(w, r)
			return
		}
		select {
		case callback <- r.URL.Query():
			fmt.Fprintln(w, "Callback received. Return to StackQL for the sign-in result.")
		default:
			http.Error(w, "Callback already received", http.StatusConflict)
		}
	})}
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = server.Shutdown(shutdown)
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case params := <-callback:
		session, err := login.Complete(deadline, params)
		if err != nil {
			return err
		}
		auth.OAuthSession = session
		return nil
	case err := <-serveErr:
		return fmt.Errorf("OAuth callback listener: %w", err)
	case <-deadline.Done():
		return deadline.Err()
	}
}

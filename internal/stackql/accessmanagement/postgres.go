package accessmanagement

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stackql-labs/omnisdk/public/authentication"
	"github.com/stackql-labs/omnisdk/public/principal"
	"github.com/xdg-go/scram"
)

const postgresMode = "postgres_scram"

var errLoginFailure = errors.New("PostgreSQL authentication failed")

type postgresKey struct{}
type postgresLogin struct {
	authority *manager
	identity  principal.Identity
}
type verifiers map[string]scram.StoredCredentials

// Parse PostgreSQL SCRAM-SHA-256 verifiers. No plaintext password is stored.
func postgresVerifiers(cfg Config) (verifiers, error) {
	if cfg.Type != postgresMode {
		if len(cfg.PostgresUsers) != 0 {
			return nil, errLoginFailure
		}
		return verifiers{}, nil
	}
	if cfg.Issuer == "" || len(cfg.PostgresUsers) == 0 ||
		len(cfg.Keys) != 0 || len(cfg.Tokens) != 0 || cfg.Audience != "" ||
		cfg.CertificateIdentity != "" || cfg.ClientCAPEM != "" {
		return nil, errLoginFailure
	}
	out := verifiers{}
	for user, v := range cfg.PostgresUsers {
		credential, err := parseVerifier(user, v)
		if err != nil {
			return nil, err
		}
		out[user] = credential
	}
	return out, nil
}

func parseVerifier(user, v string) (scram.StoredCredentials, error) {
	fields := strings.Split(v, "$")
	if user == "" || len(fields) != 3 || fields[0] != "SCRAM-SHA-256" {
		return scram.StoredCredentials{}, errLoginFailure
	}
	count, salt64, _ := strings.Cut(fields[1], ":")
	stored64, server64, _ := strings.Cut(fields[2], ":")
	countN, err := strconv.Atoi(count)
	if err != nil || countN < 4096 || countN > 10000000 {
		return scram.StoredCredentials{}, errLoginFailure
	}
	salt, err := base64.StdEncoding.DecodeString(salt64)
	if err != nil || len(salt) < 16 {
		return scram.StoredCredentials{}, errLoginFailure
	}
	stored, err := base64.StdEncoding.DecodeString(stored64)
	if err != nil || len(stored) != 32 {
		return scram.StoredCredentials{}, errLoginFailure
	}
	server, err := base64.StdEncoding.DecodeString(server64)
	if err != nil || len(server) != 32 {
		return scram.StoredCredentials{}, errLoginFailure
	}
	return scram.StoredCredentials{
		KeyFactors: scram.KeyFactors{Salt: string(salt), Iters: countN},
		StoredKey:  stored, ServerKey: server,
	}, nil
}

func (m *manager) verifyPassword(pg *pgproto3.Backend, user string) error {
	const mechanism = "SCRAM-SHA-256"
	server, err := scram.SHA256.NewServer(func(name string) (scram.StoredCredentials, error) {
		v, ok := m.users[user]
		if !ok || name != "" && name != user {
			return scram.StoredCredentials{}, errLoginFailure
		}
		return v, nil
	})
	if err != nil {
		return errLoginFailure
	}
	conversation := server.NewConversation()
	pg.Send(&pgproto3.AuthenticationSASL{AuthMechanisms: []string{mechanism}})
	if pg.Flush() != nil || pg.SetAuthType(pgproto3.AuthTypeSASL) != nil {
		return errLoginFailure
	}
	msg, err := pg.Receive()
	initial, ok := msg.(*pgproto3.SASLInitialResponse)
	if err != nil || !ok || initial.AuthMechanism != mechanism {
		return errLoginFailure
	}
	challenge, err := conversation.Step(string(initial.Data))
	if err != nil || conversation.AuthzID() != "" {
		return errLoginFailure
	}
	pg.Send(&pgproto3.AuthenticationSASLContinue{Data: []byte(challenge)})
	if pg.Flush() != nil || pg.SetAuthType(pgproto3.AuthTypeSASLContinue) != nil {
		return errLoginFailure
	}
	msg, err = pg.Receive()
	answer, ok := msg.(*pgproto3.SASLResponse)
	if err != nil || !ok {
		return errLoginFailure
	}
	final, err := conversation.Step(string(answer.Data))
	if err != nil || !conversation.Valid() {
		return errLoginFailure
	}
	pg.Send(&pgproto3.AuthenticationSASLFinal{Data: []byte(final)})
	return pg.Flush()
}

// PostgresBinding authenticates a TLS connection once. Each statement still
// resolves its directory principal and permissions through Establish.
func PostgresBinding(ctx context.Context, authority Manager, pg *pgproto3.Backend,
	state tls.ConnectionState, user string) (func(context.Context) context.Context, error) {
	m, ok := authority.(*manager)
	if !ok || !state.HandshakeComplete || user == "" {
		return nil, errLoginFailure
	}
	var bind func(context.Context) context.Context
	switch m.mode {
	case postgresMode:
		if err := m.verifyPassword(pg, user); err != nil {
			return nil, errLoginFailure
		}
		i, err := principal.NewIdentity(m.issuer, user)
		if err != nil {
			return nil, errLoginFailure
		}
		bind = func(ctx context.Context) context.Context {
			return context.WithValue(WithEvidence(ctx, authentication.Evidence{}), postgresKey{}, postgresLogin{m, i})
		}
	case "mtls":
		if len(state.VerifiedChains) == 0 {
			return nil, errLoginFailure
		}
		bind = func(ctx context.Context) context.Context {
			return WithEvidence(ctx, authentication.Evidence{TLS: &state})
		}
	default:
		return nil, errLoginFailure
	}
	_, _, closeCall, err := m.Establish(bind(ctx))
	if err != nil {
		return nil, errLoginFailure
	}
	closeCall()
	return bind, nil
}

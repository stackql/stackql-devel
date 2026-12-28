// Package statementaudit emits statement metadata only. Never include SQL,
// literals, request headers, error strings or result payloads.
package statementaudit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var endpoint atomic.Pointer[string] //nolint:gochecknoglobals // One process-wide collector set at startup.
var failures atomic.Uint64          //nolint:gochecknoglobals // Concurrent process-wide export counter.

const exportTimeout = 2 * time.Second
const responseLimit = 4096

const spanKindServer = 2

func Configure(raw string) error {
	if raw == "" {
		endpoint.Store(nil)
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return errors.New("invalid statement collector URL")
	}
	base := strings.TrimSuffix(raw, "/")
	endpoint.Store(&base)
	return nil
}

func FailedExports() uint64 { return failures.Load() }

type Event interface {
	Identify(string)
	Resource(string)
	End(string)
}
type event struct {
	start                 time.Time
	base, actor, resource string
}

func Start() Event {
	e := &event{actor: "unverified", resource: "host/sql", start: time.Now()}
	if base := endpoint.Load(); base != nil {
		e.base = *base
	}
	return e
}
func (e *event) Identify(actor string)    { e.actor = actor }
func (e *event) Resource(resource string) { e.resource = resource }

type object = map[string]any

func attribute(name, value string) object {
	return object{"key": name, "value": object{"stringValue": value}}
}
func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

func (e *event) End(outcome string) {
	if e.base == "" {
		return
	}
	end := time.Now()
	var id [24]byte
	_, _ = rand.Read(id[:])
	trace, span := hex.EncodeToString(id[:16]), hex.EncodeToString(id[16:])
	attrs := []object{attribute("principal", e.actor), attribute("action", "execute"),
		attribute("resource", e.resource), attribute("outcome", outcome)}
	record := func(name string) object {
		return object{"traceId": trace, "spanId": span,
			"timeUnixNano": nanos(end), "body": object{"stringValue": name}, "attributes": attrs}
	}
	logs := []object{record("stackql.statement"), record("stackql.audit")}
	const statusOK, statusError = 1, 2
	status := statusOK
	if outcome != "ok" {
		status = statusError
	}
	spans := []object{{"traceId": trace, "spanId": span, "name": "stackql.statement",
		"kind": spanKindServer, "startTimeUnixNano": nanos(e.start),
		"endTimeUnixNano": nanos(end), "attributes": attrs,
		"status": object{"code": status}}}
	point := object{"timeUnixNano": nanos(end), "asDouble": end.Sub(e.start).Seconds(),
		"attributes": []object{attribute("outcome", outcome)},
		"exemplars": []object{{"traceId": trace, "spanId": span,
			"timeUnixNano": nanos(end), "asDouble": end.Sub(e.start).Seconds()}}}
	metrics := []object{{"name": "stackql.statement.duration", "unit": "s",
		"gauge": object{"dataPoints": []object{point}}}}
	ctx, cancel := context.WithTimeout(context.Background(), exportTimeout)
	defer cancel()
	for _, signal := range []struct {
		path, kind, key string
		data            []object
	}{{"logs", "Logs", "logRecords", logs}, {"metrics", "Metrics", "metrics", metrics},
		{"traces", "Spans", "spans", spans}} {
		scope := object{"scope": object{"name": "stackql"}, signal.key: signal.data}
		group := object{"resource": object{
			"attributes": []object{attribute("service.name", "stackql")}},
			"scope" + signal.kind: []object{scope}}
		body, err := json.Marshal(object{"resource" + signal.kind: []object{group}})
		if err != nil || !post(ctx, e.base+"/v1/"+signal.path, body) {
			failures.Add(1)
		}
	}
}

func post(ctx context.Context, target string, body []byte) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, responseLimit))
	return err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300
}

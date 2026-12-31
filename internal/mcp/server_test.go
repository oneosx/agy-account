package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"agy-account/internal/keyring"
	"agy-account/internal/service"
	"agy-account/internal/store"
)

type stubBackend struct {
	secret []byte
}

func (s *stubBackend) Name() string    { return "stub" }
func (s *stubBackend) Available() bool { return true }
func (s *stubBackend) Get(_ context.Context, _, _ string) ([]byte, error) {
	if len(s.secret) == 0 {
		return nil, keyring.ErrNotFound
	}
	return append([]byte(nil), s.secret...), nil
}
func (s *stubBackend) Set(_ context.Context, _, _ string, secret []byte) error {
	s.secret = append([]byte(nil), secret...)
	return nil
}
func (s *stubBackend) Delete(_ context.Context, _, _ string) error {
	s.secret = nil
	return nil
}

func TestMCPServeRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	backend := &stubBackend{
		secret: []byte(`{"email":"work@corp.test","token":"t-work"}`),
	}
	svc := &service.Service{
		Store: st,
		Keyring: &keyring.Manager{
			Backend:   backend,
			Service:   keyring.DefaultService,
			Account:   keyring.DefaultAccount,
			TokenFile: filepath.Join(dir, "token"),
		},
	}

	srv := NewServer(svc, "0.1.0-test")

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"account_save","arguments":{"alias":"work","note":"team"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"account_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"account_switch","arguments":{"alias":"work"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"account_next","arguments":{"apply":false,"min_quota":10}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"account_edit","arguments":{"alias":"work","priority":5,"note":"updated"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"account_stats","arguments":{"days":7}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"account_doctor","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"account_backups","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"account_remove","arguments":{"alias":"work"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 11 {
		t.Fatalf("got %d responses, want 11:\n%s", len(lines), out.String())
	}

	for i, line := range lines {
		var resp rpcResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i, err)
		}
		if resp.Error != nil {
			t.Fatalf("line %d unexpected rpc error: %+v", i, resp.Error)
		}
	}

	if !strings.Contains(lines[3], `work@corp.test`) {
		t.Fatalf("expected account_list to include saved email, got: %s", lines[3])
	}

	optsDefault := buildMCPSwitchOptions(nil, false, false)
	if !optsDefault.DeferRestart || optsDefault.ForceRestart {
		t.Fatalf("expected nil restart_server to default to DeferRestart=true, got %+v", optsDefault)
	}
	f := false
	optsOff := buildMCPSwitchOptions(&f, false, true)
	if optsOff.DeferRestart || optsOff.RestartServer || !optsOff.Strict {
		t.Fatalf("expected restart_server=false with strict=true, got %+v", optsOff)
	}
	optsForce := buildMCPSwitchOptions(&f, true, false)
	if !optsForce.RestartServer || !optsForce.ForceRestart {
		t.Fatalf("expected force_restart=true to enable synchronous force restart, got %+v", optsForce)
	}
}

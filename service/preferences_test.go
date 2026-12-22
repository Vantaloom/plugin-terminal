package service

import (
	"connectrpc.com/connect"
	"context"
	"errors"
	"slices"
	"testing"
	np "vantaloom.dev/proto/gen/vantaloom/plugins/network_proxy/v1"
	pty "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/proc"
)

type terminalProxyTest struct{}

func (terminalProxyTest) ResolveLocalProxyEndpoint(_ context.Context, req *connect.Request[np.ResolveLocalProxyEndpointRequest]) (*connect.Response[np.ResolveLocalProxyEndpointResponse], error) {
	if req.Msg.ProxyId != "p1" {
		return nil, errors.New("missing")
	}
	return connect.NewResponse(&np.ResolveLocalProxyEndpointResponse{HttpProxyUrl: "http://127.0.0.1:9000"}), nil
}
func TestTerminalPreferencesVaultAndEnvironment(t *testing.T) {
	vault, err := config.OpenAESVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &TerminalPreferences{vault: vault, proxy: terminalProxyTest{}}
	ctx := context.Background()
	val := "demo-token"
	s := &pty.TerminalPreferences{ShellId: "pwsh", ProxyId: "p1", Variables: []*pty.TerminalEnvVariable{{Name: "ABC", Value: &val}}}
	save := func() error {
		r, err := p.SaveTerminalPreferences(ctx, connect.NewRequest(&pty.SaveTerminalPreferencesRequest{Settings: s}))
		if err == nil {
			s = r.Msg.Settings
		}
		return err
	}
	if err = save(); err != nil || s.Variables[0].Value != nil {
		t.Fatal("write/redaction", err)
	}
	if err = save(); err != nil {
		t.Fatal(err)
	}
	sh, e, err := p.launch(ctx)
	env := proc.MergeLaunchEnv([]string{"VTL_INTERNAL_TOKEN=x", "ABC=wrong", "HTTP_PROXY=wrong"}, e)
	if sh != "pwsh" || err != nil || !slices.Contains(env, "ABC=demo-token") || slices.Contains(env, "HTTP_PROXY=wrong") || !slices.Contains(env, "http_proxy=http://127.0.0.1:9000") || slices.Contains(env, "VTL_INTERNAL_TOKEN=x") {
		t.Fatal("incorrect environment", err)
	}
	s.ProxyId = "missing"
	if err = save(); err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.launch(ctx); err == nil {
		t.Fatal("proxy unavailable, expected error")
	}
	s.ProxyId = "direct"
	s.Variables = nil
	if err = save(); err != nil {
		t.Fatal(err)
	}
	_, e, err = p.launch(ctx)
	if err != nil || !slices.Contains(e, "HTTPS_PROXY=") || slices.Contains(e, "ABC=demo-token") {
		t.Fatal("direct mode or delete", err)
	}
	for _, name := range []string{"vtl_session_token", "ALL_PROXY", "x=y"} {
		s.Variables = []*pty.TerminalEnvVariable{{Name: name, Value: &val}}
		if save() == nil {
			t.Fatal("accepted", name)
		}
	}
}

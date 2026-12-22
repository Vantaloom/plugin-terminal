package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	common "vantaloom.dev/proto/gen/vantaloom/common/v1"
	np "vantaloom.dev/proto/gen/vantaloom/plugins/network_proxy/v1"
	npc "vantaloom.dev/proto/gen/vantaloom/plugins/network_proxy/v1/network_proxyv1connect"
	pty "vantaloom.dev/proto/gen/vantaloom/pty/v1"
	pc "vantaloom.dev/proto/gen/vantaloom/pty/v1/ptyv1connect"
	"vantaloom.dev/sdk/go/config"
	"vantaloom.dev/sdk/go/transport"
)

const terminalScope = "builtin.terminal-sessions"

type terminalConfig struct {
	Shell     string
	Proxy     string
	NoProxy   string
	Variables map[string]string
	Revision  uint64
}
type TerminalPreferences struct {
	mu    sync.Mutex
	vault config.Vault
	proxy interface {
		ResolveLocalProxyEndpoint(context.Context, *connect.Request[np.ResolveLocalProxyEndpointRequest]) (*connect.Response[np.ResolveLocalProxyEndpointResponse], error)
	}
}

func (c *CapabilityHandler) RegisterPreferences(mux *http.ServeMux, gw *Gateway) {
	p := &TerminalPreferences{vault: config.NewRemoteVault(c.env.VaultClient(), nil), proxy: npc.NewNetworkProxyServiceClient(c.env.CapabilityClient("network.proxy"), c.env.KernelURL)}
	c.preferences = p
	opts := transport.DefaultHandlerOptions()
	path, h := pc.NewTerminalPreferencesServiceHandler(p, opts...)
	mux.Handle(path, h)
	// Overwrite any launch environment supplied by an external caller. Forward only
	// the validated per-node configuration to the locally authenticated daemon.
	mux.Handle(pc.TerminalSessionsServiceCreateTerminalSessionProcedure, connect.NewUnaryHandler(pc.TerminalSessionsServiceCreateTerminalSessionProcedure, func(ctx context.Context, req *connect.Request[pty.CreateTerminalSessionRequest]) (*connect.Response[pty.CreateTerminalSessionResponse], error) {
		shell, env, err := p.launch(ctx)
		if err != nil {
			return nil, err
		}
		if req.Msg.ShellId == "" {
			req.Msg.ShellId = shell
		}
		req.Msg.LaunchEnv = env
		client, err := gw.terminalClient(ctx, true)
		if err != nil {
			return nil, err
		}
		return client.CreateTerminalSession(ctx, connect.NewRequest(req.Msg))
	}, opts...))
	mux.Handle(pc.TerminalSessionsServiceRestartTerminalSessionProcedure, connect.NewUnaryHandler(pc.TerminalSessionsServiceRestartTerminalSessionProcedure, func(ctx context.Context, req *connect.Request[pty.RestartTerminalSessionRequest]) (*connect.Response[pty.RestartTerminalSessionResponse], error) {
		_, env, err := p.launch(ctx)
		if err != nil {
			return nil, err
		}
		req.Msg.LaunchEnv = env
		client, err := gw.terminalClient(ctx, true)
		if err != nil {
			return nil, err
		}
		return client.RestartTerminalSession(ctx, connect.NewRequest(req.Msg))
	}, opts...))
}
func (p *TerminalPreferences) read(ctx context.Context) (terminalConfig, error) {
	var cfg terminalConfig
	ref, err := config.NewSecretRef(terminalScope, "launch")
	if err != nil {
		return cfg, err
	}
	raw, err := p.vault.ResolveSecret(ctx, ref)
	if errors.Is(err, config.ErrSecretNotFound) {
		return terminalConfig{Proxy: "inherit"}, nil
	}
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal(raw, &cfg)
	return cfg, err
}
func (c terminalConfig) public() *pty.TerminalPreferences {
	m := &pty.TerminalPreferences{ShellId: c.Shell, ProxyId: c.Proxy, NoProxy: c.NoProxy, Revision: c.Revision}
	for name := range c.Variables {
		m.Variables = append(m.Variables, &pty.TerminalEnvVariable{Name: name})
	}
	sort.Slice(m.Variables, func(i, j int) bool { return m.Variables[i].Name < m.Variables[j].Name })
	return m
}
func (p *TerminalPreferences) GetTerminalPreferences(ctx context.Context, _ *connect.Request[pty.GetTerminalPreferencesRequest]) (*connect.Response[pty.GetTerminalPreferencesResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pty.GetTerminalPreferencesResponse{Settings: c.public()}), nil
}

var envName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]*$")

func reserved(k string) bool {
	switch k {
	case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
		return true
	}
	return strings.HasPrefix(k, "VTL_")
}
func (p *TerminalPreferences) SaveTerminalPreferences(ctx context.Context, req *connect.Request[pty.SaveTerminalPreferencesRequest]) (*connect.Response[pty.SaveTerminalPreferencesResponse], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg.Settings
	if m == nil || m.Revision != prev.Revision {
		return nil, connect.NewError(connect.CodeAborted, errors.New("终端配置已变化，请重新打开设置"))
	}
	cfg := terminalConfig{Shell: strings.TrimSpace(m.ShellId), Proxy: strings.TrimSpace(m.ProxyId), NoProxy: strings.TrimSpace(m.NoProxy), Revision: prev.Revision + 1, Variables: map[string]string{}}
	if cfg.Proxy == "" {
		cfg.Proxy = "inherit"
	}
	if strings.ContainsAny(cfg.NoProxy+cfg.Proxy, "\r\n\x00") || strings.Contains(cfg.Proxy, "://") {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("请从代理列表选择出口"))
	}
	seen := map[string]bool{}
	for _, v := range m.Variables {
		name := strings.TrimSpace(v.GetName())
		k := strings.ToUpper(name)
		if !envName.MatchString(name) || reserved(k) || seen[k] || strings.ContainsRune(v.GetValue(), 0) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("变量名无效、重复或被保留: %s", name))
		}
		seen[k] = true
		if v.Value == nil {
			old, ok := prev.Variables[name]
			if !ok {
				return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("新变量需要填写值"))
			}
			cfg.Variables[name] = old
		} else {
			cfg.Variables[name] = v.GetValue()
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if len(raw) > 128*1024 {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("终端环境变量过大"))
	}
	if _, err = p.vault.PutSecret(ctx, terminalScope, "launch", raw); err != nil {
		return nil, err
	}
	return connect.NewResponse(&pty.SaveTerminalPreferencesResponse{Settings: cfg.public()}), nil
}
func (p *TerminalPreferences) launch(ctx context.Context) (string, []string, error) {
	if p == nil {
		return "", nil, nil
	}
	p.mu.Lock()
	c, err := p.read(ctx)
	p.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	var env []string
	for name, v := range c.Variables {
		env = append(env, name+"="+v)
	}
	if c.Proxy != "" && c.Proxy != "inherit" {
		endpoint := ""
		if c.Proxy != "direct" {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			r, err := p.proxy.ResolveLocalProxyEndpoint(pctx, connect.NewRequest(&np.ResolveLocalProxyEndpointRequest{Target: &common.NodeTarget{NodeId: "local"}, ProxyId: c.Proxy}))
			if err != nil {
				return "", nil, fmt.Errorf("终端代理解析失败: %w", err)
			}
			if !r.Msg.Direct {
				endpoint = r.Msg.HttpProxyUrl
				u, e := url.Parse(endpoint)
				if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
					return "", nil, errors.New("终端代理地址无效")
				}
			} else if c.Proxy != "default" {
				return "", nil, errors.New("指定的终端代理不可用")
			}
		}
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
			env = append(env, k+"="+endpoint, strings.ToLower(k)+"="+endpoint)
		}
		env = append(env, "NO_PROXY="+c.NoProxy, "no_proxy="+c.NoProxy)
	}
	return c.Shell, env, nil
}

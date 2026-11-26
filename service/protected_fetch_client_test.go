package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticSSRFResolver map[string][]net.IPAddr

func (r staticSSRFResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, fmt.Errorf("unexpected lookup for %s", host)
}

func staticProtection(protection *common.SSRFProtection) func() (*common.SSRFProtection, bool, error) {
	return func() (*common.SSRFProtection, bool, error) {
		return protection, true, nil
	}
}

func testConn(t *testing.T) net.Conn {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})
	return clientConn
}

func configureSSRFTestFetchSetting(t *testing.T) {
	t.Helper()
	fetchSetting := system_setting.GetFetchSetting()
	original := *fetchSetting
	t.Cleanup(func() {
		*fetchSetting = original
	})

	fetchSetting.EnableSSRFProtection = true
	fetchSetting.AllowPrivateIp = false
	fetchSetting.DomainFilterGroupsEnabled = false
	fetchSetting.DomainFilterGroups = nil
	fetchSetting.IPFilterGroupsEnabled = false
	fetchSetting.IPFilterGroups = nil
	fetchSetting.DomainFilterMode = false
	fetchSetting.IpFilterMode = false
	fetchSetting.DomainList = nil
	fetchSetting.IpList = nil
	fetchSetting.AllowedPorts = []string{"80", "443"}
	fetchSetting.ApplyIPFilterForDomain = true
}

func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()
	parsedURL, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsedURL
}

func TestProtectedFetchDialerRejectsPrivateReboundAddress(t *testing.T) {
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {{IP: net.ParseIP("127.0.0.1")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			t.Fatalf("dialContext should not be called for blocked address %s", address)
			return nil, nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")

	require.Error(t, err)
	require.Nil(t, conn)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerRejectsMixedResolvedIPs(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("10.0.0.1")},
				{IP: net.ParseIP("8.8.8.8")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.Error(t, err)
	require.Nil(t, conn)

	require.Empty(t, dialed)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerDialsWhenAllResolvedIPsAllowed(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("8.8.8.8")},
				{IP: net.ParseIP("1.1.1.1")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"8.8.8.8:443"}, dialed)
}

func TestProtectedFetchDialerAllowsPrivateIPWhenWhitelisted(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"internal.example": {{IP: net.ParseIP("10.1.2.3")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         true,
			DomainFilterMode:       false,
			IpFilterMode:           true,
			IpList:                 []string{"10.0.0.0/8"},
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "internal.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"10.1.2.3:80"}, dialed)
}

func TestProtectedFetchDialerSkipsResolvedIPCheckWhenDisabled(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: false,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"safe.example:80"}, dialed)
}

func TestGetSSRFProtectedHTTPClientFallsBackToDefaultClientWhenProtectionDisabled(t *testing.T) {
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	originalHTTPClient := httpClient
	originalProtectedClient := ssrfProtectedHTTPClient
	t.Cleanup(func() {
		*fetchSetting = originalFetchSetting
		httpClient = originalHTTPClient
		ssrfProtectedHTTPClient = originalProtectedClient
	})

	fetchSetting.EnableSSRFProtection = false
	expected := &http.Client{}
	httpClient = expected
	ssrfProtectedHTTPClient = &http.Client{}

	require.Same(t, expected, GetSSRFProtectedHTTPClient())
}

func TestProtectedFetchRoundTripperUsesConfiguredProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("stop after proxy dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Equal(t, []string{"127.0.0.1:3128"}, dialed)
}

func TestProtectedFetchRoundTripperRejectsPrivateTargetBeforeProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("proxy should not be dialed")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://localhost/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperNoProxyUsesProtectedDialer(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("unexpected direct dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return nil, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperReusesTransportPerProxy(t *testing.T) {
	client := newProtectedFetchHTTPClientWithDialer(nil, nil, nil)
	roundTripper, ok := client.Transport.(*ssrfProtectedRoundTripper)
	require.True(t, ok)

	direct := roundTripper.transportFor(nil)
	directAgain := roundTripper.transportFor(nil)
	proxied := roundTripper.transportFor(mustParseURL(t, "http://127.0.0.1:3128"))

	require.Same(t, direct, directAgain)
	require.NotSame(t, direct, proxied)
	require.True(t, direct.ForceAttemptHTTP2)
	require.False(t, direct.DisableKeepAlives)
}

func TestFetchFiltersApplyToConfiguredTokenGroups(t *testing.T) {
	cases := []struct {
		name       string
		group      string
		userGroup  string
		usingGroup string
		scoped     bool
		groups     []string
		whitelist  bool
		target     string
		wantError  string
	}{
		{name: "legacy domain blacklist", target: "https://blocked.example", wantError: "domain in blacklist"},
		{name: "selected domain blacklist", group: "restricted", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example", wantError: "domain in blacklist"},
		{name: "unselected domain blacklist", group: "other", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example"},
		{name: "selected domain whitelist", group: "restricted", scoped: true, groups: []string{"restricted"}, whitelist: true, target: "https://other.example", wantError: "domain not in whitelist"},
		{name: "unselected domain whitelist", group: "other", scoped: true, groups: []string{"restricted"}, whitelist: true, target: "https://other.example"},
		{name: "selected IP blacklist", group: "restricted", scoped: true, groups: []string{"restricted"}, target: "https://8.8.8.8", wantError: "ip in blacklist"},
		{name: "unselected IP blacklist", group: "other", scoped: true, groups: []string{"restricted"}, target: "https://8.8.8.8"},
		{name: "selected IP whitelist", group: "restricted", scoped: true, groups: []string{"restricted"}, whitelist: true, target: "https://1.1.1.1", wantError: "ip not in whitelist"},
		{name: "unselected IP whitelist", group: "other", scoped: true, groups: []string{"restricted"}, whitelist: true, target: "https://1.1.1.1"},
		{name: "empty selection", group: "restricted", scoped: true, whitelist: true, target: "https://other.example"},
		{name: "no token group", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example"},
		{name: "user group fallback", userGroup: "restricted", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example", wantError: "domain in blacklist"},
		{name: "token group takes precedence", group: "other", userGroup: "restricted", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example"},
		{name: "auto group remains auto", group: "auto", usingGroup: "restricted", scoped: true, groups: []string{"restricted"}, target: "https://blocked.example"},
		{name: "auto can be selected", group: "auto", usingGroup: "other", scoped: true, groups: []string{"auto"}, target: "https://blocked.example", wantError: "domain in blacklist"},
		{name: "private IP restriction remains global", group: "other", scoped: true, target: "https://127.0.0.1", wantError: "private IP address not allowed"},
		{name: "port restriction remains global", group: "other", scoped: true, target: "https://8.8.8.8:1234", wantError: "port 1234 is not allowed"},
		{name: "scheme restriction remains global", group: "other", scoped: true, target: "file:///etc/passwd", wantError: "unsupported protocol"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configureSSRFTestFetchSetting(t)
			setting := system_setting.GetFetchSetting()
			setting.ApplyIPFilterForDomain = false
			setting.DomainFilterGroupsEnabled = tc.scoped
			setting.DomainFilterGroups = tc.groups
			setting.IPFilterGroupsEnabled = tc.scoped
			setting.IPFilterGroups = tc.groups
			setting.DomainFilterMode = tc.whitelist
			setting.IpFilterMode = tc.whitelist
			setting.DomainList = []string{"blocked.example"}
			setting.IpList = []string{"8.8.8.8"}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			common.SetContextKey(c, constant.ContextKeyTokenGroup, tc.group)
			common.SetContextKey(c, constant.ContextKeyUserGroup, tc.userGroup)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, tc.usingGroup)
			ctx := FetchRequestContext(c)
			err := ValidateSSRFProtectedFetchURL(tc.target, ctx)
			if tc.wantError == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.wantError)
			}
		})
	}
}

func TestFetchDomainAndIPGroupScopesAreIndependent(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	setting := system_setting.GetFetchSetting()
	setting.ApplyIPFilterForDomain = false
	setting.DomainFilterGroupsEnabled = true
	setting.DomainFilterGroups = []string{"domain-only"}
	setting.IPFilterGroupsEnabled = true
	setting.IPFilterGroups = []string{"ip-only"}
	setting.DomainList = []string{"blocked.example"}
	setting.IpList = []string{"8.8.8.0/24"}
	for _, group := range []string{"domain-only", "ip-only"} {
		ctx := context.WithValue(t.Context(), fetchTokenGroupKey{}, group)
		domainErr := ValidateSSRFProtectedFetchURL("https://blocked.example", ctx)
		ipErr := ValidateSSRFProtectedFetchURL("https://8.8.8.8", ctx)
		assert.Equal(t, group == "domain-only", domainErr != nil)
		assert.Equal(t, group == "ip-only", ipErr != nil)
	}
}

func TestProtectedFetchDialerScopesResolvedIPRules(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	setting := system_setting.GetFetchSetting()
	setting.IPFilterGroupsEnabled = true
	setting.IPFilterGroups = []string{"restricted"}
	setting.IpList = []string{"8.8.8.0/24"}
	for _, group := range []string{"restricted", "other"} {
		t.Run(group, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), fetchTokenGroupKey{}, group)
			dialer := &protectedFetchDialer{
				resolver: staticSSRFResolver{"safe.example": {{IP: net.ParseIP("8.8.8.8")}}},
				dialContext: func(context.Context, string, string) (net.Conn, error) {
					return testConn(t), nil
				},
			}
			conn, err := dialer.DialContext(ctx, "tcp", "safe.example:443")
			if group == "restricted" {
				assert.ErrorContains(t, err, "ip in blacklist")
				assert.Nil(t, conn)
			} else {
				require.NoError(t, err)
				require.NotNil(t, conn)
			}
		})
	}
}

func TestDownloadRetainsGroupScopeAcrossRedirects(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	setting := system_setting.GetFetchSetting()
	setting.AllowPrivateIp = true
	setting.AllowedPorts = nil
	setting.IPFilterGroupsEnabled = true
	setting.IPFilterGroups = []string{"restricted"}
	setting.IpList = []string{"8.8.8.8"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://8.8.8.8/result", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "downloaded")
	}))
	defer server.Close()
	originalClient := ssrfProtectedHTTPClient
	t.Cleanup(func() { ssrfProtectedHTTPClient = originalClient })
	ssrfProtectedHTTPClient = newProtectedFetchHTTPClientWithProxy(nil,
		func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}, nil, func(*http.Request) (*url.URL, error) { return nil, nil })
	defer ssrfProtectedHTTPClient.CloseIdleConnections()
	for _, group := range []string{"restricted", "other"} {
		ctx := context.WithValue(t.Context(), fetchTokenGroupKey{}, group)
		resp, err := DoDownloadRequestWithContext(ctx, server.URL+"/redirect")
		if group == "restricted" {
			assert.ErrorContains(t, err, "ip in blacklist")
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusFound, resp.StatusCode)
		} else {
			require.NoError(t, err)
			data, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			require.NoError(t, readErr)
			assert.Equal(t, "downloaded", string(data))
		}
	}
}

func TestWorkerDownloadScopesRulesBeforeForwarding(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	setting := system_setting.GetFetchSetting()
	setting.IPFilterGroupsEnabled = true
	setting.IPFilterGroups = []string{"restricted"}
	setting.IpList = []string{"8.8.8.8"}
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload WorkerRequest
		if !assert.NoError(t, common.DecodeJson(r.Body, &payload)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		assert.Equal(t, "https://8.8.8.8/image", payload.URL)
		_, _ = io.WriteString(w, "worker download")
	}))
	defer worker.Close()
	originalURL := system_setting.WorkerUrl
	originalClient := httpClient
	system_setting.WorkerUrl = worker.URL
	httpClient = worker.Client()
	t.Cleanup(func() {
		system_setting.WorkerUrl = originalURL
		httpClient = originalClient
	})
	for _, group := range []string{"restricted", "other"} {
		ctx := context.WithValue(t.Context(), fetchTokenGroupKey{}, group)
		response, err := DoDownloadRequestWithContext(ctx, "https://8.8.8.8/image")
		if group == "restricted" {
			assert.ErrorContains(t, err, "ip in blacklist")
			assert.Nil(t, response)
		} else {
			require.NoError(t, err)
			data, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			require.NoError(t, readErr)
			assert.Equal(t, "worker download", string(data))
		}
	}
}

package system_setting

import (
	"net"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const GroupIPFilterOptionKey = "group_ip_filter.policy"
const DefaultGroupIPFilterPolicy = `{"enabled":false,"mode":"whitelist","groups":[],"ip_list":[]}`

// GroupIPFilterPolicy applies to the token's configured group, or the user's
// group when unset. Auto tokens match "auto" before routing. A group rule and
// the token's own allowlist must both permit the client IP.
type GroupIPFilterPolicy struct {
	Enabled bool     `json:"enabled"`
	Mode    string   `json:"mode"`
	Groups  []string `json:"groups"`
	IPList  []string `json:"ip_list"`
}

type groupIPFilterSnapshot struct {
	source string
	policy *GroupIPFilterPolicy
	err    error
}

var groupIPFilterCache atomic.Pointer[groupIPFilterSnapshot]

func init() {
	// Keep enabling, groups, mode and addresses in a single option update.
	config.GlobalConfig.Register("group_ip_filter", &struct {
		Policy string `json:"policy"`
	}{Policy: DefaultGroupIPFilterPolicy})
}

func ParseGroupIPFilterPolicy(value string) (*GroupIPFilterPolicy, error) {
	var policy *GroupIPFilterPolicy
	if err := common.UnmarshalJsonStr(value, &policy); err != nil || policy == nil {
		return nil, common.NewMessage("Invalid inbound IP filter configuration")
	}
	if policy.Mode != "whitelist" && policy.Mode != "blacklist" {
		return nil, common.NewMessage("Inbound IP filter mode must be whitelist or blacklist")
	}
	for _, group := range policy.Groups {
		if group == "" || strings.TrimSpace(group) != group {
			return nil, common.NewMessage("Inbound IP filter groups must contain non-empty names without surrounding spaces")
		}
	}
	if policy.Enabled && len(policy.Groups) == 0 {
		return nil, common.NewMessage("Select at least one token group before enabling inbound IP filtering")
	}
	for i, entry := range policy.IPList {
		entry = strings.TrimSpace(entry)
		if net.ParseIP(entry) == nil {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return nil, common.NewMessage("Inbound IP filters must contain valid IP addresses or CIDR ranges")
			}
		}
		policy.IPList[i] = entry
	}
	return policy, nil
}

// CurrentGroupIPFilterPolicy caches an immutable parsed option and observes
// local option changes on every request. Invalid persisted policy fails closed.
func CurrentGroupIPFilterPolicy() (*GroupIPFilterPolicy, error) {
	common.OptionMapRWMutex.RLock()
	source, exists := common.OptionMap[GroupIPFilterOptionKey]
	common.OptionMapRWMutex.RUnlock()
	if !exists {
		source = DefaultGroupIPFilterPolicy
	}
	if cached := groupIPFilterCache.Load(); cached != nil && cached.source == source {
		return cached.policy, cached.err
	}
	policy, err := ParseGroupIPFilterPolicy(source)
	groupIPFilterCache.Store(&groupIPFilterSnapshot{source: source, policy: policy, err: err})
	return policy, err
}

func (p *GroupIPFilterPolicy) AppliesTo(group string) bool {
	return p.Enabled && slices.Contains(p.Groups, group)
}

func (p *GroupIPFilterPolicy) Allows(group string, ip net.IP) bool {
	if !p.AppliesTo(group) {
		return true
	}
	if ip == nil {
		return false
	}
	listed := common.IsIpInCIDRList(ip, p.IPList)
	if p.Mode == "whitelist" {
		return listed
	}
	return !listed
}

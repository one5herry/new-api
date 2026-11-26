package middleware

import (
	"net"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

type tokenIPAccessError struct {
	status     int
	messageKey string
}

func checkTokenIPAccess(c *gin.Context, token *model.Token, userGroup string) *tokenIPAccessError {
	group := token.Group
	if group == "" {
		group = userGroup
	}
	policy, err := system_setting.CurrentGroupIPFilterPolicy()
	if err != nil {
		return denyTokenIPAccess(c, token, group, http.StatusServiceUnavailable, i18n.MsgAuthGroupIPFilterUnavailable, "policy_invalid")
	}
	allowedIPs := token.GetIpLimits()
	if len(allowedIPs) == 0 && !policy.AppliesTo(group) {
		return nil
	}
	// ClientIP honors configured trusted proxies. Never trust a forwarding
	// header directly: public peers must not select their own client IP.
	ip := net.ParseIP(c.ClientIP())
	if ip == nil {
		return denyTokenIPAccess(c, token, group, http.StatusForbidden, i18n.MsgAuthClientIPUnresolved, "client_ip_invalid")
	}
	if len(allowedIPs) > 0 && !common.IsIpInCIDRList(ip, allowedIPs) {
		return denyTokenIPAccess(c, token, group, http.StatusForbidden, i18n.MsgAuthTokenIPNotAllowed, "token_ip_denied")
	}
	if !policy.Allows(group, ip) {
		return denyTokenIPAccess(c, token, group, http.StatusForbidden, i18n.MsgAuthGroupIPNotAllowed, "group_ip_denied")
	}
	return nil
}

func denyTokenIPAccess(c *gin.Context, token *model.Token, group string, status int, messageKey, reason string) *tokenIPAccessError {
	logger.LogWarn(c, common.LogText("Inbound IP access denied: user_id=%d token_id=%d group=%q client_ip=%s reason=%s", token.UserId, token.Id, group, c.ClientIP(), reason))
	return &tokenIPAccessError{status: status, messageKey: messageKey}
}

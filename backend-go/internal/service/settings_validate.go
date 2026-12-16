package service

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// settingsSchema defines every key that the administrator settings API may
// write. Rejecting unknown keys prevents accidental persistence of arbitrary
// configuration and makes sensitive-value auditing deterministic.
type settingRule struct {
	kind     string // bool, int, string, url
	min, max int
	maxLen   int
}

var settingsSchema = map[string]settingRule{
	// Site / presentation.
	"site_title": {kind: "string", maxLen: 200}, "site_subtitle": {kind: "string", maxLen: 300},
	"copyright_text": {kind: "string", maxLen: 500}, "contact_qq_group": {kind: "string", maxLen: 100},
	"contact_wechat_qr": {kind: "string", maxLen: 500}, "contact_email": {kind: "string", maxLen: 100},
	"systemName": {kind: "string", maxLen: 200}, "systemDescription": {kind: "string", maxLen: 500},
	"defaultLanguage": {kind: "string", maxLen: 20}, "timezone": {kind: "string", maxLen: 100},
	"site_url": {kind: "url", maxLen: 500},
	// Mail / notifications.
	"smtp_server": {kind: "string", maxLen: 255}, "smtp_port": {kind: "int", min: 1, max: 65535},
	"smtp_email": {kind: "string", maxLen: 255}, "smtp_password": {kind: "string", maxLen: 500},
	"smtp_ssl": {kind: "bool"}, "sender_name": {kind: "string", maxLen: 200},
	"notify_user_reg": {kind: "bool"}, "notify_order_create": {kind: "bool"}, "notify_key_used": {kind: "bool"},
	"notify_sys_maint": {kind: "bool"}, "notify_sec_alert": {kind: "bool"},
	"tpl_user_reg": {kind: "string", maxLen: 20000}, "tpl_order_notify": {kind: "string", maxLen: 20000},
	"tpl_sys_maint": {kind: "string", maxLen: 20000},
	// Backup / runtime.
	"autoBackup": {kind: "bool"}, "backupFrequency": {kind: "string", maxLen: 30},
	"backupRetention": {kind: "int", min: 1, max: 365}, "dataCompression": {kind: "bool"},
	"api_enabled": {kind: "bool"}, "api_key": {kind: "string", maxLen: 255},
	"jwt_access_ttl_min": {kind: "int", min: 1, max: 1440}, "jwt_refresh_ttl_min": {kind: "int", min: 60, max: 525600},
	// Payment.
	"payment_enabled": {kind: "bool"}, "epay_api_url": {kind: "url", maxLen: 500},
	"epay_pid": {kind: "string", maxLen: 100}, "epay_key": {kind: "string", maxLen: 500},
	"epay_notify_url": {kind: "url", maxLen: 500}, "epay_return_url": {kind: "url", maxLen: 500},
	"epay_recharge_notify_url": {kind: "url", maxLen: 500},
	// Balance wallet. Amounts are integer cents; 0 means no limit for max caps.
	"balance_enabled": {kind: "bool"}, "balance_pay_enabled": {kind: "bool"}, "balance_recharge_enabled": {kind: "bool"},
	"balance_admin_adjust_limit_cents": {kind: "int", min: 0, max: 1000000000000},
	"balance_max_cents":                {kind: "int", min: 0, max: 1000000000000},
	// OAuth / login.
	"oauth_url": {kind: "url", maxLen: 500}, "oauth_appid": {kind: "string", maxLen: 200},
	"oauth_appkey": {kind: "string", maxLen: 500}, "oauth_login_types": {kind: "string", maxLen: 200},
	"oauth_callback_domain": {kind: "url", maxLen: 500}, "qqLogin": {kind: "bool"},
	"authenticatorLogin": {kind: "bool"}, "aggregatedLogin": {kind: "bool"},
	// WeChat.
	"wechat_appid": {kind: "string", maxLen: 200}, "wechat_secret": {kind: "string", maxLen: 500},
	"wechat_enabled": {kind: "bool"}, "wechat_login_enabled": {kind: "bool"},
	// Feature switches / integrations.
	"plugin_enabled": {kind: "bool"}, "ai_enabled": {kind: "bool"}, "blockchain_enabled": {kind: "bool"},
	"tenant_enabled": {kind: "bool"}, "ai_api_url": {kind: "url", maxLen: 500},
	"ai_api_key": {kind: "string", maxLen: 500}, "ai_model": {kind: "string", maxLen: 100},
}

// ValidateSettings checks allowed keys, types, ranges and cross-field payment
// consistency. It never logs or returns values for sensitive keys.
func ValidateSettings(values map[string]string) error {
	for key, value := range values {
		rule, ok := settingsSchema[key]
		if !ok {
			return NewAppError(400, "不支持的设置项: "+key)
		}
		if rule.kind == "bool" {
			switch value {
			case "1":
				values[key], value = "true", "true"
			case "0":
				values[key], value = "false", "false"
			}
		}
		if len(value) > rule.maxLen && rule.maxLen > 0 {
			return NewAppError(400, "设置项内容过长: "+key)
		}
		switch rule.kind {
		case "bool":
			if value != "true" && value != "false" && value != "1" && value != "0" {
				return NewAppError(400, "设置项必须为布尔值: "+key)
			}
		case "int":
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < rule.min || n > rule.max {
				return NewAppError(400, fmt.Sprintf("设置项 %s 必须在 %d-%d 之间", key, rule.min, rule.max))
			}
		case "url":
			if value != "" {
				candidate := value
				// These two settings accept a bare domain (the OAuth service
				// normalizes a missing scheme to http:// at use time).
				if (key == "site_url" || key == "oauth_callback_domain") && !strings.Contains(candidate, "://") {
					candidate = "http://" + candidate
				}
				u, err := url.Parse(candidate)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return NewAppError(400, "设置项 URL 格式不正确: "+key)
				}
			}
		}
	}
	if enabled, ok := values["payment_enabled"]; ok && (enabled == "true" || enabled == "1") {
		if strings.TrimSpace(values["epay_key"]) == "" || strings.TrimSpace(values["epay_pid"]) == "" || strings.TrimSpace(values["epay_api_url"]) == "" {
			return NewAppError(400, "开启支付前必须完整配置 epay_key、epay_pid 和 epay_api_url")
		}
	}
	return nil
}

// SensitiveSettingKeys returns the key names (never values) that should get an
// explicit audit entry when changed.
func SensitiveSettingKeys(values map[string]string) []string {
	var keys []string
	for key := range values {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") ||
			strings.Contains(lower, "key") || strings.Contains(lower, "appkey") || strings.Contains(lower, "token") {
			keys = append(keys, key)
		}
	}
	return keys
}

package handler

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"xxgkami/backend/internal/service"
)

func (h *Handler) GetAllSettings(c *gin.Context) {
	svc := &service.SettingsService{Core: h.Core}
	role, _ := c.Get("role")
	isAdmin := role == "admin" || role == "super_admin"
	if !isAdmin {
		// Anonymous visitors only receive the public presentation whitelist;
		// secrets (SMTP, payment, OAuth, AI, WeChat, binding tokens) never leave
		// the administrator-only response.
		SuccessMsg(c, "Success", svc.Public())
		return
	}
	SuccessMsg(c, "Success", svc.All())
}

func (h *Handler) SaveSettings(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		Fail(c, 400, "请求参数错误")
		return
	}
	values := make(map[string]string, len(raw))
	for k, v := range raw {
		values[k] = toStringValue(v)
	}
	if err := (&service.SettingsService{Core: h.Core}).Save(values); err != nil {
		HandleError(c, err)
		return
	}
	h.audit(c, "settings.save", "更新系统设置")
	if sensitive := service.SensitiveSettingKeys(values); len(sensitive) > 0 {
		h.audit(c, "settings.save.sensitive", "更新敏感设置项: "+strings.Join(sensitive, ","))
	}
	SuccessMsg(c, "保存成功", nil)
}

func (h *Handler) TestEmail(c *gin.Context) {
	var req struct {
		To string `json:"to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.To) == "" {
		Fail(c, 400, "收件人不能为空")
		return
	}
	// SMTP host/port/account always come from persisted settings. The request
	// body can never override them (which would turn this endpoint into an
	// arbitrary SMTP relay).
	if err := h.Core.Mail.SendTestEmail(strings.TrimSpace(req.To), nil); err != nil {
		Fail(c, 500, "发送失败: "+err.Error())
		return
	}
	c.String(200, "测试邮件发送成功")
}

func toStringValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

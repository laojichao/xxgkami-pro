package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
)

// legacyResponse mirrors the PHP api/verify.php response envelope.
type legacyResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

func legacyFail(c *gin.Context, status, code int, message string) {
	c.JSON(status, legacyResponse{Code: code, Message: message, Data: map[string]any{}})
}

// LegacyVerify implements the original PHP /api/verify.php contract, including
// its error codes and messages, so existing clients keep working after the Go
// migration. Both plain and advanced cards are supported.
func (h *Handler) LegacyVerify(c *gin.Context) {
	settings := &service.SettingsService{Core: h.Core}
	if !settings.Bool("api_enabled", true) {
		c.JSON(http.StatusForbidden, legacyResponse{Code: 2, Message: "API接口未启用", Data: nil})
		return
	}

	cardKey, deviceID, bodyAPIKey, machineCode := legacyParams(c)
	apiKeySecret := strings.TrimSpace(c.GetHeader("X-API-KEY"))
	if apiKeySecret == "" && c.Request.Method == http.MethodGet {
		apiKeySecret = strings.TrimSpace(c.Query("api_key"))
	}
	if apiKeySecret == "" {
		apiKeySecret = bodyAPIKey
	}
	var apiKey model.ApiKey
	if apiKeySecret == "" || h.Core.DB.Where("api_key = ? AND status = 1", apiKeySecret).First(&apiKey).Error != nil {
		c.JSON(http.StatusUnauthorized, legacyResponse{Code: 4, Message: "API密钥无效或已禁用", Data: nil})
		return
	}
	h.Core.DB.Model(&model.ApiKey{}).Where("id = ?", apiKey.ID).Updates(map[string]any{
		"use_count":     gorm.Expr("COALESCE(use_count, 0) + 1"),
		"last_use_time": time.Now(),
	})

	verifyMethod := "get"
	if c.Request.Method == http.MethodPost {
		verifyMethod = "post"
	}
	card, err := service.NewCardService(h.Core).UseLegacyCard(cardKey, deviceID, c.ClientIP(), apiKeySecret, machineCode, verifyMethod)
	if err != nil {
		status, code := legacyErrorStatus(err)
		legacyFail(c, status, code, legacyErrorMessage(err))
		return
	}
	count := card.CardType == "count"
	message := "验证成功"
	if count {
		message = fmt.Sprintf("验证成功，剩余次数：%d", card.RemainingCount)
	}
	var expire *time.Time
	if card.EncryptionType == "advanced" && card.ExpireTime == nil {
		var status model.CardStatus
		if err := h.Core.DB.Where("card_hash = ?", card.EncryptedKey).First(&status).Error; err == nil {
			expire = status.ExpireTime
		}
	} else {
		expire = card.ExpireTime
	}
	data := legacyCardData(card, count, expire)
	// Echo the key the caller supplied, not the stored hash/marker.
	data["card_key"] = cardKey
	c.JSON(http.StatusOK, legacyResponse{Code: 0, Message: message, Data: data})
}

// legacyErrorMessage returns only API-safe error text. Unexpected database or
// internal errors must not be reflected to unauthenticated legacy clients.
func legacyErrorMessage(err error) string {
	var appErr *service.AppError
	if errors.As(err, &appErr) {
		return appErr.Message
	}
	return "验证失败，请稍后重试"
}

// legacyErrorStatus maps the shared CardService errors to the legacy API's
// numeric error codes while keeping the HTTP status consistent.
func legacyErrorStatus(err error) (int, int) {
	status := http.StatusBadRequest
	var appErr *service.AppError
	if errors.As(err, &appErr) && appErr.Code >= 400 && appErr.Code <= 599 {
		status = appErr.Code
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "不允许重复验证"):
		return http.StatusForbidden, 6
	case strings.Contains(msg, "次数"):
		return http.StatusForbidden, 7
	case strings.Contains(msg, "停用"), strings.Contains(msg, "停止使用"), strings.Contains(msg, "禁用"):
		return http.StatusForbidden, 5
	case strings.Contains(msg, "已过期"), strings.Contains(msg, "设备"), strings.Contains(msg, "卡密"):
		return status, 1
	default:
		return status, 1
	}
}

func legacyParams(c *gin.Context) (string, string, string, string) {
	if c.Request.Method == http.MethodPost {
		raw := map[string]any{}
		// Consume the body according to its real content type. Calling
		// ShouldBindJSON unconditionally would swallow form-encoded bodies and
		// break classic PHP clients that post card_key/device_id as a form.
		if strings.Contains(strings.ToLower(c.ContentType()), "json") {
			_ = c.ShouldBindJSON(&raw)
		}
		_ = c.Request.ParseForm()
		for k, v := range c.Request.PostForm {
			if len(v) > 0 {
				raw[k] = v[0]
			}
		}
		for k, v := range c.Request.URL.Query() {
			if _, exists := raw[k]; !exists && len(v) > 0 {
				raw[k] = v[0]
			}
		}
		return rawString(raw, "card_key"), rawString(raw, "device_id"), rawString(raw, "api_key"), rawString(raw, "machine_code")
	}
	return strings.TrimSpace(c.Query("card_key")), strings.TrimSpace(c.Query("device_id")), strings.TrimSpace(c.Query("api_key")), strings.TrimSpace(c.Query("machine_code"))
}

func legacyCardData(card *model.Card, count bool, expire *time.Time) map[string]any {
	data := map[string]any{
		"card_key":       card.CardKey,
		"status":         card.Status,
		"use_time":       formatTime(card.UseTime),
		"card_type":      card.CardType,
		"device_id":      card.DeviceID,
		"allow_reverify": card.AllowReverify,
	}
	if count {
		data["total_count"] = card.TotalCount
		data["remaining_count"] = card.RemainingCount
	} else {
		data["expire_time"] = formatTime(expire)
		if card.CardType == "time" {
			data["duration"] = card.Duration
		}
	}
	return data
}

// LegacyQuery is intentionally not implemented: returning a fake success made
// clients believe a query had run. A 501 tells integrations to use the current
// card query endpoint instead.
func (h *Handler) LegacyQuery(c *gin.Context) {
	legacyFail(c, http.StatusNotImplemented, 1, "Legacy 查询接口暂未实现")
}

func formatTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format("2006-01-02 15:04:05")
}

func rawString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

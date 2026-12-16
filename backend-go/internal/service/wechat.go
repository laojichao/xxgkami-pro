package service

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/util"
)

// WeChatService implements the roadmap "微信小程序/公众号" integration.
type WeChatService struct {
	Core *Core
}

// Access tokens are cached process-wide because WeChatService is constructed
// per request.
var (
	wechatCacheMu sync.Mutex
	wechatCache   = map[string]wechatToken{}
	wechatHTTP    = &http.Client{Timeout: 10 * time.Second}
)

type wechatToken struct {
	Token     string
	ExpiresAt time.Time
}

func (s *WeChatService) Config() map[string]any {
	settings := &SettingsService{Core: s.Core}
	return map[string]any{
		"appId": settings.Get("wechat_appid", ""), "enabled": settings.Get("wechat_enabled", "false") == "true",
		"loginEnabled": settings.Get("wechat_login_enabled", "false") == "true",
	}
}

func (s *WeChatService) accessToken() (string, error) {
	wechatCacheMu.Lock()
	if t, ok := wechatCache["access_token"]; ok && time.Now().Before(t.ExpiresAt) {
		wechatCacheMu.Unlock()
		return t.Token, nil
	}
	wechatCacheMu.Unlock()

	settings := &SettingsService{Core: s.Core}
	appID := settings.Get("wechat_appid", "")
	secret := settings.Get("wechat_secret", "")
	if appID == "" || secret == "" {
		return "", fmt.Errorf("微信配置不完整")
	}
	resp, err := wechatHTTP.Get(fmt.Sprintf("https://api.weixin.qq.com/cgi-bin/token?grant_type=client_credential&appid=%s&secret=%s", url.QueryEscape(appID), url.QueryEscape(secret)))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.AccessToken == "" {
		return "", fmt.Errorf("获取微信 access_token 失败: %s", parsed.ErrMsg)
	}
	wechatCacheMu.Lock()
	wechatCache["access_token"] = wechatToken{Token: parsed.AccessToken, ExpiresAt: time.Now().Add(time.Duration(parsed.ExpiresIn-300) * time.Second)}
	wechatCacheMu.Unlock()
	return parsed.AccessToken, nil
}

func (s *WeChatService) JSSDKConfig(pageURL string) (map[string]any, error) {
	if strings.TrimSpace(pageURL) == "" {
		return nil, NewAppError(400, "页面地址不能为空")
	}
	siteURL := (&SettingsService{Core: s.Core}).Get("site_url", "")
	if siteURL != "" {
		site, siteErr := url.Parse(siteURL)
		page, pageErr := url.Parse(pageURL)
		if siteErr != nil || pageErr != nil || site.Host == "" || page.Host != site.Host {
			return nil, NewAppError(400, "页面地址不在允许的站点域名内")
		}
	}
	token, err := s.accessToken()
	if err != nil {
		return nil, err
	}
	wechatCacheMu.Lock()
	cachedTicket, hasTicket := wechatCache["jsapi_ticket"]
	wechatCacheMu.Unlock()
	if hasTicket && time.Now().Before(cachedTicket.ExpiresAt) {
		return s.signJSSDK(cachedTicket.Token, pageURL), nil
	}
	ticketResp, err := wechatHTTP.Get("https://api.weixin.qq.com/cgi-bin/ticket/getticket?access_token=" + url.QueryEscape(token) + "&type=jsapi")
	if err != nil {
		return nil, err
	}
	defer ticketResp.Body.Close()
	body, _ := io.ReadAll(ticketResp.Body)
	var parsed struct {
		Ticket string `json:"ticket"`
	}
	_ = json.Unmarshal(body, &parsed)
	if parsed.Ticket == "" {
		return nil, fmt.Errorf("获取 jsapi_ticket 失败")
	}
	wechatCacheMu.Lock()
	wechatCache["jsapi_ticket"] = wechatToken{Token: parsed.Ticket, ExpiresAt: time.Now().Add(7000 * time.Second)}
	wechatCacheMu.Unlock()
	return s.signJSSDK(parsed.Ticket, pageURL), nil
}

func (s *WeChatService) signJSSDK(ticket, pageURL string) map[string]any {
	nonce := util.RandomAlnum(16)
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	raw := fmt.Sprintf("jsapi_ticket=%s&noncestr=%s&timestamp=%s&url=%s", ticket, nonce, timestamp, pageURL)
	sum := sha1.Sum([]byte(raw))
	return map[string]any{"appId": (&SettingsService{Core: s.Core}).Get("wechat_appid", ""),
		"timestamp": timestamp, "nonceStr": nonce, "signature": hex.EncodeToString(sum[:])}
}

func (s *WeChatService) Login(code string) (map[string]any, error) {
	settings := &SettingsService{Core: s.Core}
	if settings.Get("wechat_login_enabled", "false") != "true" {
		return nil, NewAppError(403, "微信登录未启用")
	}
	appID := settings.Get("wechat_appid", "")
	secret := settings.Get("wechat_secret", "")
	if appID == "" || secret == "" {
		return nil, NewAppError(400, "微信登录未配置")
	}
	resp, err := wechatHTTP.Get(fmt.Sprintf("https://api.weixin.qq.com/sns/jscode2session?appid=%s&secret=%s&js_code=%s&grant_type=authorization_code",
		url.QueryEscape(appID), url.QueryEscape(secret), url.QueryEscape(code)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var session struct {
		OpenID  string `json:"openid"`
		UnionID string `json:"unionid"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &session); err != nil || session.OpenID == "" {
		return nil, NewAppError(400, "微信登录失败: "+session.ErrMsg)
	}
	var social model.SocialUser
	if err := s.Core.DB.Where("social_uid = ? AND social_type = ?", session.OpenID, "wechat").First(&social).Error; err == nil {
		var user model.User
		if err := s.Core.DB.First(&user, social.UserID).Error; err != nil {
			return nil, NewAppError(400, "微信绑定用户不存在")
		}
		if user.Status != 1 {
			return nil, NewAppError(403, "账号已被禁用")
		}
		return s.loginResult(&user)
	}
	registerToken, err := s.Core.JWT.Sign(util.JWTClaims{"socialUid": session.OpenID, "socialType": "wechat", "nickname": "微信用户"}, "register", 10*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("生成注册令牌失败: %w", err)
	}
	return map[string]any{"needRegister": true, "registerToken": registerToken, "nickname": "微信用户"}, nil
}

func (s *WeChatService) loginResult(user *model.User) (map[string]any, error) {
	access, err := s.Core.JWT.AccessToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, fmt.Errorf("生成访问令牌失败: %w", err)
	}
	refresh, err := s.Core.JWT.RefreshToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, fmt.Errorf("生成刷新令牌失败: %w", err)
	}
	now := time.Now()
	if err := s.Core.DB.Model(user).Updates(map[string]any{"last_login_time": now,
		"login_count":  gorm.Expr("login_count + 1"),
		"access_token": access, "refresh_token": refresh}).Error; err != nil {
		return nil, err
	}
	return map[string]any{"token": access, "refreshToken": refresh, "userInfo": map[string]any{
		"id": user.ID, "username": user.Username, "nickname": user.Nickname, "avatar": user.Avatar, "role": "user"}}, nil
}

func (s *WeChatService) Bind(userID uint, code string) error {
	settings := &SettingsService{Core: s.Core}
	if settings.Get("wechat_appid", "") == "" {
		return NewAppError(400, "微信登录未配置")
	}
	resp, err := wechatHTTP.Get(fmt.Sprintf("https://api.weixin.qq.com/sns/jscode2session?appid=%s&secret=%s&js_code=%s&grant_type=authorization_code",
		url.QueryEscape(settings.Get("wechat_appid", "")), url.QueryEscape(settings.Get("wechat_secret", "")), url.QueryEscape(code)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var session struct {
		OpenID string `json:"openid"`
	}
	_ = json.Unmarshal(body, &session)
	if session.OpenID == "" {
		return NewAppError(400, "微信授权失败")
	}
	var count int64
	s.Core.DB.Model(&model.SocialUser{}).Where("social_uid = ? AND social_type = ? AND user_id <> ?", session.OpenID, "wechat", userID).Count(&count)
	if count > 0 {
		return NewAppError(400, "该微信已绑定其他账号")
	}
	s.Core.DB.Where("user_id = ? AND social_type = ?", userID, "wechat").Delete(&model.SocialUser{})
	now := time.Now()
	return s.Core.DB.Create(&model.SocialUser{UserID: userID, SocialUID: session.OpenID, SocialType: "wechat", CreateTime: now}).Error
}

func NewWeChatService(core *Core) *WeChatService { return &WeChatService{Core: core} }

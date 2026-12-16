package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/util"
)

// OAuthService integrates the aggregated login provider used by the PHP/Java
// versions (connect.php protocol).
type OAuthService struct{ Core *Core }

type oauthResponse struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	URL       string `json:"url"`
	SocialUID string `json:"social_uid"`
	Nickname  string `json:"nickname"`
	Avatar    string `json:"avatar"`
}

func (s *OAuthService) config() (apiURL, appID, appKey, callbackDomain string) {
	settings := &SettingsService{Core: s.Core}
	apiURL = strings.TrimRight(settings.Get("oauth_url", "https://baoxian18.com"), "/")
	appID = settings.Get("oauth_appid", "")
	appKey = settings.Get("oauth_appkey", "")
	callbackDomain = settings.Get("oauth_callback_domain", "")
	if callbackDomain == "" {
		callbackDomain = settings.Get("site_url", "http://localhost:5173")
	}
	if !strings.HasPrefix(callbackDomain, "http://") && !strings.HasPrefix(callbackDomain, "https://") {
		callbackDomain = "http://" + callbackDomain
	}
	callbackDomain = strings.TrimRight(callbackDomain, "/")
	return
}

func (s *OAuthService) GetLoginURL(providerType string, bindUserID uint) (string, error) {
	apiURL, appID, appKey, callbackDomain := s.config()
	state := util.RandomHex(32)
	now := time.Now()
	// Best-effort cleanup so the state table does not grow without bound.
	s.Core.DB.Where("expires_at < ?", now).Delete(&model.OAuthState{})
	if err := s.Core.DB.Create(&model.OAuthState{
		State: state, Provider: providerType, BindUserID: bindUserID,
		ExpiresAt: now.Add(10 * time.Minute), CreateTime: now,
	}).Error; err != nil {
		return "", NewAppError(500, "创建登录状态失败")
	}
	query := url.Values{
		"act": {"login"}, "appid": {appID}, "appkey": {appKey}, "type": {providerType},
		"redirect_uri": {callbackDomain + "/api/oauth/callback"}, "state": {state},
	}
	req, _ := http.NewRequest(http.MethodGet, apiURL+"/connect.php?"+query.Encode(), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := util.NewSafeHTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return "", NewAppError(500, "获取登录地址失败: "+err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var parsed oauthResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", NewAppError(500, "登录服务返回异常")
	}
	if parsed.Code != 0 || parsed.URL == "" {
		msg := parsed.Msg
		if msg == "" {
			msg = "获取登录地址失败"
		}
		return "", NewAppError(500, msg)
	}
	return parsed.URL, nil
}

func (s *OAuthService) HandleCallback(providerType, code, state, ip, userAgent string) (map[string]any, error) {
	state = strings.TrimSpace(state)
	if state == "" {
		return nil, NewAppError(400, "OAuth state 缺失")
	}
	var oauthState model.OAuthState
	now := time.Now()
	err := s.Core.DB.Where("state = ? AND provider = ? AND used = ? AND expires_at > ?", state, providerType, false, now).
		First(&oauthState).Error
	if err != nil {
		return nil, NewAppError(400, "OAuth state 无效或已过期")
	}
	// Atomic single-use consumption; a replay loses this update and is rejected.
	res := s.Core.DB.Model(&model.OAuthState{}).
		Where("id = ? AND used = ?", oauthState.ID, false).
		Update("used", true)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, NewAppError(400, "OAuth state 已被使用")
	}
	apiURL, appID, appKey, _ := s.config()
	query := url.Values{"act": {"callback"}, "appid": {appID}, "appkey": {appKey}, "code": {code}}
	req, _ := http.NewRequest(http.MethodGet, apiURL+"/connect.php?"+query.Encode(), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := util.NewSafeHTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, NewAppError(500, "登录失败: "+err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var parsed oauthResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, NewAppError(500, "登录服务返回异常")
	}
	if parsed.Code != 0 || parsed.SocialUID == "" {
		msg := parsed.Msg
		if msg == "" {
			msg = "授权失败"
		}
		return nil, NewAppError(400, msg)
	}
	var social model.SocialUser
	err = s.Core.DB.Where("social_uid = ? AND social_type = ?", parsed.SocialUID, providerType).First(&social).Error
	if err == nil && oauthState.BindUserID > 0 && social.UserID != oauthState.BindUserID {
		return nil, NewAppError(400, "该社交账号已绑定其他用户")
	}
	if err != nil {
		// A logged-in user started this OAuth flow to bind a social account.
		// Bind it directly instead of asking them to register a second account.
		if oauthState.BindUserID > 0 {
			var user model.User
			if err := s.Core.DB.First(&user, oauthState.BindUserID).Error; err != nil {
				return nil, NewAppError(400, "绑定的用户不存在")
			}
			if user.Status != 1 {
				return nil, NewAppError(403, "用户已被禁用")
			}
			if err := s.Core.DB.Create(&model.SocialUser{
				UserID: oauthState.BindUserID, SocialUID: parsed.SocialUID, SocialType: providerType, CreateTime: now,
			}).Error; err != nil {
				return nil, err
			}
			return map[string]any{"bound": true}, nil
		}
		claims := util.JWTClaims{
			"socialUid": parsed.SocialUID, "socialType": providerType, "nickname": parsed.Nickname,
		}
		registerToken, err := s.Core.JWT.Sign(claims, "register", 10*time.Minute)
		if err != nil {
			return nil, err
		}
		return map[string]any{"needRegister": true, "registerToken": registerToken, "nickname": parsed.Nickname}, nil
	}
	if oauthState.BindUserID > 0 {
		return map[string]any{"bound": true}, nil
	}
	var user model.User
	if err := s.Core.DB.First(&user, social.UserID).Error; err != nil {
		return nil, NewAppError(400, "绑定的用户不存在")
	}
	if user.Status != 1 {
		return nil, NewAppError(403, "用户已被禁用")
	}
	access, err := s.Core.JWT.AccessToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	refresh, err := s.Core.JWT.RefreshToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	if err := s.Core.DB.Model(&user).Updates(map[string]any{
		"last_login_time": now, "last_login_ip": ip,
		"login_count": user.LoginCount + 1, "access_token": access, "refresh_token": refresh,
	}).Error; err != nil {
		return nil, err
	}
	sessionToken := util.RandomHex(32)
	if err := s.Core.DB.Create(&model.UserSession{
		UserID: user.ID, SessionToken: sessionToken, RefreshTokenHash: util.SHA256Hex(refresh),
		DeviceInfo: "OAuth", IPAddress: ip, UserAgent: userAgent,
		ExpiresAt: now.Add(s.Core.JWT.RefreshTTL), CreateTime: &now, LastActivity: &now,
	}).Error; err != nil {
		// Session bookkeeping must not turn a successful OAuth login into a
		// failure; refresh tokens still work through the users table.
		_ = err
	}
	return map[string]any{"token": access, "refreshToken": refresh, "userInfo": map[string]any{
		"id": user.ID, "username": user.Username, "nickname": user.Nickname, "email": string(user.Email),
		"avatar": user.Avatar, "role": "user",
	}}, nil
}

func (s *OAuthService) CallbackURL(needRegister bool, token, refreshToken, nickname, state string) string {
	_, _, _, domain := s.config()
	if needRegister {
		return fmt.Sprintf("%s/#/oauth/callback?needRegister=true&registerToken=%s&nickname=%s&state=%s", domain,
			url.QueryEscape(token), url.QueryEscape(nickname), url.QueryEscape(state))
	}
	return fmt.Sprintf("%s/#/oauth/callback?token=%s&refreshToken=%s&state=%s", domain, url.QueryEscape(token), url.QueryEscape(refreshToken), url.QueryEscape(state))
}

func NewOAuthService(core *Core) *OAuthService { return &OAuthService{Core: core} }

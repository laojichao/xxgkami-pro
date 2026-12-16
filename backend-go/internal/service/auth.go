package service

import (
	"errors"
	"fmt"
	"log"
	"net/mail"
	"strings"
	"time"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/util"
)

type AuthService struct{ Core *Core }

func NewAuthService(core *Core) *AuthService { return &AuthService{Core: core} }

type userInfo struct {
	ID           uint   `json:"id"`
	Username     string `json:"username"`
	Nickname     string `json:"nickname,omitempty"`
	Email        string `json:"email,omitempty"`
	Avatar       string `json:"avatar,omitempty"`
	Role         string `json:"role"`
	IsSuperAdmin bool   `json:"isSuperAdmin,omitempty"`
	TotpEnabled  bool   `json:"totpEnabled,omitempty"`
}

// LoginAdmin authenticates an administrator. Returns ErrTOTPRequired when the
// account has 2FA enabled but no code was supplied.
func (a *AuthService) LoginAdmin(username, password, totpCode, ip string) (map[string]any, error) {
	var admin model.Admin
	err := a.Core.DB.Where("username = ?", username).First(&admin).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !util.VerifyPassword(password, admin.Password)) {
		return nil, NewAppError(400, "用户名或密码错误")
	}
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(admin.Password, "$2") {
		if hash, hashErr := util.HashPassword(password); hashErr == nil {
			a.Core.DB.Model(&admin).Update("password", hash)
		}
	}
	if admin.TotpEnabled {
		if strings.TrimSpace(totpCode) == "" {
			return map[string]any{"requireTotp": true}, NewAppError(401, "TOTP_REQUIRED")
		}
		if !util.VerifyTOTP(admin.TotpSecret, totpCode) {
			return nil, NewAppError(400, "验证码错误")
		}
	}
	access, err := a.Core.JWT.AccessToken(admin.Username, util.JWTClaims{"role": "admin", "id": admin.ID, "ver": admin.TokenVersion})
	if err != nil {
		return nil, err
	}
	refresh, err := a.Core.JWT.RefreshToken(admin.Username, util.JWTClaims{"role": "admin", "id": admin.ID, "ver": admin.TokenVersion})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	a.Core.DB.Model(&admin).Updates(map[string]any{"last_login": now, "access_token": access, "refresh_token": refresh})
	a.Core.Audit.Log(admin.ID, admin.Username, "login", "管理员登录", ip)
	return map[string]any{
		"userInfo":     userInfo{ID: admin.ID, Username: admin.Username, Email: admin.Email, Role: "admin", IsSuperAdmin: admin.Role == "super_admin", TotpEnabled: admin.TotpEnabled},
		"token":        access,
		"refreshToken": refresh,
	}, nil
}

func (a *AuthService) LoginUser(username, password, ip, userAgent string) (map[string]any, error) {
	var user model.User
	err := a.Core.DB.Where("(username = ? OR email = ?) AND status = 1", username, username).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !util.VerifyPassword(password, user.Password)) {
		return nil, NewAppError(400, "用户名或密码错误")
	}
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(user.Password, "$2") {
		if hash, hashErr := util.HashPassword(password); hashErr == nil {
			a.Core.DB.Model(&user).Update("password", hash)
		}
	}
	access, err := a.Core.JWT.AccessToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	refresh, err := a.Core.JWT.RefreshToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	a.Core.DB.Model(&user).Updates(map[string]any{
		"last_login_time": now, "last_login_ip": ip,
		"login_count": gorm.Expr("login_count + 1"), "access_token": access, "refresh_token": refresh,
	})
	// SessionToken is an opaque random value used only to identify the device
	// row; it is not the refresh JWT, so a database leak cannot be replayed as
	// a bearer token. The refresh hash lets Refresh rotate the row atomically.
	sessionToken := util.RandomHex(32)
	if err := a.Core.DB.Create(&model.UserSession{
		UserID: user.ID, SessionToken: sessionToken, RefreshTokenHash: util.SHA256Hex(refresh),
		DeviceInfo: deviceName(userAgent), IPAddress: ip, UserAgent: userAgent,
		ExpiresAt: now.Add(a.Core.JWT.RefreshTTL), CreateTime: &now, LastActivity: &now,
	}).Error; err != nil {
		log.Printf("create user session for user %d failed: %v", user.ID, err)
	}
	return map[string]any{
		"userInfo":     userInfo{ID: user.ID, Username: user.Username, Nickname: user.Nickname, Email: string(user.Email), Avatar: user.Avatar, Role: "user"},
		"token":        access,
		"refreshToken": refresh,
	}, nil
}

func deviceName(ua string) string {
	switch {
	case strings.Contains(strings.ToLower(ua), "micromessenger"):
		return "微信小程序"
	case strings.Contains(strings.ToLower(ua), "mobile"):
		return "移动端"
	case strings.Contains(strings.ToLower(ua), "mac"):
		return "macOS"
	case strings.Contains(strings.ToLower(ua), "windows"):
		return "Windows"
	default:
		return "Web"
	}
}

func (a *AuthService) Refresh(refreshToken string) (map[string]any, error) {
	claims, err := a.Core.JWT.Parse(refreshToken)
	if err != nil || util.ClaimString(claims, "type") != "refresh" {
		return nil, NewAppError(401, "刷新令牌无效或已过期")
	}
	role := util.ClaimString(claims, "role")
	subject := util.ClaimString(claims, "sub")
	if role == "admin" {
		var admin model.Admin
		if err := a.Core.DB.Where("username = ? AND refresh_token = ?", subject, refreshToken).First(&admin).Error; err != nil {
			return nil, NewAppError(401, "刷新令牌无效或已过期")
		}
		if util.ClaimInt(claims, "ver") != admin.TokenVersion {
			return nil, NewAppError(401, "登录状态已失效，请重新登录")
		}
		token, err := a.Core.JWT.AccessToken(admin.Username, util.JWTClaims{"role": "admin", "id": admin.ID, "ver": admin.TokenVersion})
		if err != nil {
			return nil, err
		}
		newRefresh, err := a.Core.JWT.RefreshToken(admin.Username, util.JWTClaims{"role": "admin", "id": admin.ID, "ver": admin.TokenVersion})
		if err != nil {
			return nil, err
		}
		// Compare-and-swap: a second use of the old token loses the race and
		// is rejected, so every refresh token is strictly single-use.
		res := a.Core.DB.Model(&model.Admin{}).
			Where("id = ? AND refresh_token = ?", admin.ID, refreshToken).
			Updates(map[string]any{"access_token": token, "refresh_token": newRefresh, "last_login": time.Now()})
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, NewAppError(401, "刷新令牌已失效，请重新登录")
		}
		return map[string]any{"token": token, "refreshToken": newRefresh}, nil
	}
	var user model.User
	if err := a.Core.DB.Where("username = ? AND refresh_token = ? AND status = 1", subject, refreshToken).First(&user).Error; err != nil {
		return nil, NewAppError(401, "刷新令牌无效或已过期")
	}
	if util.ClaimInt(claims, "ver") != user.TokenVersion {
		return nil, NewAppError(401, "登录状态已失效，请重新登录")
	}
	token, err := a.Core.JWT.AccessToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	newRefresh, err := a.Core.JWT.RefreshToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	if err != nil {
		return nil, err
	}
	oldHash := util.SHA256Hex(refreshToken)
	newHash := util.SHA256Hex(newRefresh)
	now := time.Now()
	sessionToken := util.RandomHex(32)
	err = a.Core.DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.User{}).
			Where("id = ? AND refresh_token = ?", user.ID, refreshToken).
			Updates(map[string]any{"access_token": token, "refresh_token": newRefresh})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return NewAppError(401, "刷新令牌已失效，请重新登录")
		}
		var session model.UserSession
		sessionFound := tx.Where("user_id = ? AND refresh_token_hash = ?", user.ID, oldHash).
			Order("id DESC").First(&session).Error == nil
		if sessionFound {
			// Update exactly one row: legacy databases may contain duplicate
			// hashes from logins issued in the same second, and updating all
			// matches would collide on the unique session_token.
			res = tx.Model(&model.UserSession{}).Where("id = ?", session.ID).
				Updates(map[string]any{
					"session_token": sessionToken, "refresh_token_hash": newHash,
					"expires_at": now.Add(a.Core.JWT.RefreshTTL), "last_activity": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return NewAppError(401, "刷新令牌已失效，请重新登录")
			}
			return nil
		}
		// Sessions created before this change have no refresh hash. Create a
		// fresh row rather than reusing the refresh JWT as a session key.
		return tx.Create(&model.UserSession{
			UserID: user.ID, SessionToken: sessionToken, RefreshTokenHash: newHash,
			DeviceInfo: "Web", ExpiresAt: now.Add(a.Core.JWT.RefreshTTL),
			CreateTime: &now, LastActivity: &now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": token, "refreshToken": newRefresh}, nil
}

func (a *AuthService) Logout(id uint, role string) error {
	if role == "admin" {
		return a.Core.DB.Model(&model.Admin{}).Where("id = ?", id).Updates(map[string]any{
			"access_token": "", "refresh_token": "",
			"token_version": gorm.Expr("token_version + 1"),
		}).Error
	}
	return a.Core.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", id).Delete(&model.UserSession{}).Error; err != nil {
			return err
		}
		return tx.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{
			"access_token": "", "refresh_token": "",
			"token_version": gorm.Expr("token_version + 1"),
		}).Error
	})
}

func (a *AuthService) GetUserInfo(id uint, role string) (any, error) {
	if role == "admin" {
		var admin model.Admin
		if err := a.Core.DB.First(&admin, id).Error; err != nil {
			return nil, NewAppError(404, "用户不存在")
		}
		return userInfo{ID: admin.ID, Username: admin.Username, Email: admin.Email, Role: "admin", IsSuperAdmin: admin.Role == "super_admin", TotpEnabled: admin.TotpEnabled}, nil
	}
	var user model.User
	if err := a.Core.DB.First(&user, id).Error; err != nil {
		return nil, NewAppError(404, "用户不存在")
	}
	return userInfo{ID: user.ID, Username: user.Username, Nickname: user.Nickname, Email: string(user.Email), Avatar: user.Avatar, Role: "user"}, nil
}

func (a *AuthService) UpdateAdmin(id uint, username, password, email string) error {
	var admin model.Admin
	if err := a.Core.DB.First(&admin, id).Error; err != nil {
		return NewAppError(404, "管理员不存在")
	}
	updates := map[string]any{}
	if username != "" && username != admin.Username {
		var count int64
		a.Core.DB.Model(&model.Admin{}).Where("username = ? AND id <> ?", username, id).Count(&count)
		if count > 0 {
			return NewAppError(400, "用户名已存在")
		}
		updates["username"] = username
	}
	if email != "" {
		updates["email"] = email
	}
	if password != "" {
		hash, err := util.HashPassword(password)
		if err != nil {
			return err
		}
		updates["password"] = hash
		updates["token_version"] = gorm.Expr("token_version + 1")
		updates["access_token"] = ""
		updates["refresh_token"] = ""
	}
	return a.Core.DB.Model(&admin).Updates(updates).Error
}

func (a *AuthService) SendEmailCode(email, codeType string) (map[string]any, error) {
	email = strings.TrimSpace(email)
	if !validEmail(email) {
		return nil, NewAppError(400, "邮箱格式不正确")
	}
	if codeType == "" {
		codeType = "register"
	}
	var recent int64
	a.Core.DB.Model(&model.VerificationCode{}).Where("email = ? AND create_time > ?", email, time.Now().Add(-1*time.Hour)).Count(&recent)
	if recent >= 10 {
		return nil, NewAppError(429, "验证码发送过于频繁，请稍后再试")
	}
	var last model.VerificationCode
	if err := a.Core.DB.Where("email = ? AND type = ?", email, codeType).Order("id DESC").First(&last).Error; err == nil {
		if time.Since(last.CreateTime) < 60*time.Second {
			return nil, NewAppError(429, "请 60 秒后再试")
		}
	}
	if codeType == "register" {
		var count int64
		a.Core.DB.Model(&model.User{}).Where("email = ?", email).Count(&count)
		if count > 0 {
			return nil, NewAppError(400, "该邮箱已被注册")
		}
	}
	code, err := util.RandomDigits(6)
	if err != nil {
		return nil, NewAppError(500, "验证码生成失败")
	}
	// Keep valid historical rows so the hourly rate limit above cannot be
	// bypassed by deleting the previous code on every send. Expired rows are
	// pruned; verifyCode always reads the newest row for the e-mail/scene.
	a.Core.DB.Where("email = ? AND type = ? AND create_time < ?", email, codeType, time.Now().Add(-1*time.Hour)).
		Delete(&model.VerificationCode{})
	vc := model.VerificationCode{
		Email: email, Code: a.hashVerificationCode(email, codeType, code), Type: codeType,
		ExpireTime: time.Now().Add(5 * time.Minute), CreateTime: time.Now(),
	}
	if err := a.Core.DB.Create(&vc).Error; err != nil {
		return nil, err
	}
	if err := a.Core.Mail.SendVerificationEmail(email, code, codeType); err != nil {
		a.Core.DB.Delete(&vc)
		return nil, NewAppError(500, "邮件发送失败: "+err.Error())
	}
	result := map[string]any{"message": "验证码已发送"}
	settings := &SettingsService{Core: a.Core}
	if (settings.Get("smtp_server", "") == "" || settings.Get("smtp_email", "") == "" || settings.Get("smtp_password", "") == "") && a.Core.Cfg.GinMode != "release" {
		result["devCode"] = code // development convenience only; never expose in release
	}
	return result, nil
}

func validEmail(email string) bool {
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email && strings.Contains(email, "@")
}

func (a *AuthService) hashVerificationCode(email, codeType, code string) string {
	// Bind the hash to e-mail and scene, and pepper it with the server secret
	// so a leaked database cannot be brute-forced offline (6 digits is tiny).
	return util.SHA256Hex(strings.ToLower(strings.TrimSpace(email)) + "|" + codeType + "|" + code + "|" + a.Core.Cfg.JWTSecret)
}

func (a *AuthService) verifyCode(email, code, codeType string) error {
	if code == "" {
		return NewAppError(400, "请输入邮箱验证码")
	}
	var vc model.VerificationCode
	err := a.Core.DB.Where("email = ? AND type = ?", email, codeType).Order("id DESC").First(&vc).Error
	if err != nil || time.Now().After(vc.ExpireTime) {
		return NewAppError(400, "验证码错误或已过期")
	}
	if vc.Attempts >= 5 {
		a.Core.DB.Delete(&model.VerificationCode{}, vc.ID)
		return NewAppError(429, "验证码尝试次数过多，请重新获取")
	}
	if vc.Code != a.hashVerificationCode(email, codeType, code) {
		a.Core.DB.Model(&model.VerificationCode{}).Where("id = ?", vc.ID).
			UpdateColumn("attempts", gorm.Expr("attempts + 1"))
		return NewAppError(400, "验证码错误或已过期")
	}
	// Consume exactly once: the conditional delete prevents two concurrent
	// requests from both succeeding with the same code.
	res := a.Core.DB.Where("id = ? AND code = ?", vc.ID, vc.Code).Delete(&model.VerificationCode{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return NewAppError(400, "验证码错误或已过期")
	}
	return nil
}

func (a *AuthService) Register(req model.RegisterRequest, ip string) (map[string]any, error) {
	code := req.EmailCode
	if code == "" {
		code = req.Code
	}
	if err := a.verifyCode(req.Email, code, "register"); err != nil {
		return nil, err
	}
	if req.Username == "" || req.Password == "" {
		return nil, NewAppError(400, "用户名和密码不能为空")
	}
	if len(req.Password) < 6 {
		return nil, NewAppError(400, "密码长度不能少于6位")
	}
	var count int64
	a.Core.DB.Model(&model.User{}).Where("username = ?", req.Username).Count(&count)
	if count > 0 {
		return nil, NewAppError(400, "用户名已存在")
	}
	a.Core.DB.Model(&model.User{}).Where("email = ?", req.Email).Count(&count)
	if count > 0 {
		return nil, NewAppError(400, "邮箱已被注册")
	}
	hash, err := util.HashPassword(req.Password)
	if err != nil {
		return nil, err
	}
	nickname := req.Nickname
	if nickname == "" {
		nickname = req.Username
	}
	now := time.Now()
	user := model.User{Username: req.Username, Email: model.NullableString(req.Email), Password: hash, Nickname: nickname, Phone: req.Phone,
		Status: 1, EmailVerified: 1, RegisterIP: ip, CreateTime: &now, UpdateTime: &now}
	if err := a.Core.DB.Create(&user).Error; err != nil {
		return nil, err
	}
	a.assignFirstAPIKey(user.ID)
	a.Core.DB.Where("email = ? AND type = ?", req.Email, "register").Delete(&model.VerificationCode{})
	a.Core.Mail.SendRegistrationSuccess(req.Email)
	a.Core.Hooks.Dispatch("user.registered", map[string]any{"userId": user.ID, "username": user.Username, "email": string(user.Email)})
	return map[string]any{"id": user.ID, "username": user.Username}, nil
}

// RegisterBind completes an OAuth registration: the temporary register token
// carries socialUid/socialType claims issued by the OAuth callback.
func (a *AuthService) RegisterBind(req model.RegisterBindRequest, ip string) (map[string]any, error) {
	claims, err := a.Core.JWT.Parse(req.RegisterToken)
	if err != nil {
		return nil, NewAppError(400, "注册凭证无效或已过期")
	}
	socialUID := util.ClaimString(claims, "socialUid")
	socialType := util.ClaimString(claims, "socialType")
	if socialUID == "" || socialType == "" {
		return nil, NewAppError(400, "注册凭证无效")
	}
	if req.Username == "" || req.Password == "" {
		return nil, NewAppError(400, "用户名和密码不能为空")
	}
	if len(req.Password) < 6 {
		return nil, NewAppError(400, "密码长度不能少于6位")
	}
	var count int64
	a.Core.DB.Model(&model.User{}).Where("username = ?", req.Username).Count(&count)
	if count > 0 {
		return nil, NewAppError(400, "用户名已存在")
	}
	if req.Email != "" {
		a.Core.DB.Model(&model.User{}).Where("email = ?", req.Email).Count(&count)
		if count > 0 {
			return nil, NewAppError(400, "邮箱已被注册")
		}
	}
	hash, err := util.HashPassword(req.Password)
	if err != nil {
		return nil, err
	}
	nickname := util.ClaimString(claims, "nickname")
	if nickname == "" {
		nickname = req.Username
	}
	now := time.Now()
	emailVerified := 0
	if req.Email != "" {
		if strings.TrimSpace(req.EmailCode) == "" {
			return nil, NewAppError(400, "请先完成邮箱验证")
		}
		if err := a.verifyCode(req.Email, req.EmailCode, "register"); err != nil {
			return nil, err
		}
		emailVerified = 1
	}
	user := model.User{Username: req.Username, Email: model.NullableString(req.Email), Password: hash, Nickname: nickname, Phone: req.Phone,
		Status: 1, EmailVerified: emailVerified, RegisterIP: ip, CreateTime: &now, UpdateTime: &now}
	create := a.Core.DB
	if user.Email == "" {
		create = create.Omit("email")
	}
	if err := create.Create(&user).Error; err != nil {
		return nil, err
	}
	a.Core.DB.Create(&model.SocialUser{UserID: user.ID, SocialUID: socialUID, SocialType: socialType, CreateTime: now})
	a.assignFirstAPIKey(user.ID)
	access, _ := a.Core.JWT.AccessToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	refresh, _ := a.Core.JWT.RefreshToken(user.Username, util.JWTClaims{"role": "user", "id": user.ID, "ver": user.TokenVersion})
	a.Core.DB.Model(&user).Updates(map[string]any{"access_token": access, "refresh_token": refresh,
		"last_login_time": now, "last_login_ip": ip, "login_count": 1})
	return map[string]any{"token": access, "refreshToken": refresh, "userInfo": map[string]any{
		"id": user.ID, "username": user.Username, "nickname": user.Nickname, "email": string(user.Email),
		"avatar": user.Avatar, "role": "user",
	}}, nil
}

func (a *AuthService) assignFirstAPIKey(userID uint) {
	var key model.ApiKey
	err := a.Core.DB.Where("id NOT IN (SELECT DISTINCT api_key_id FROM user_api_keys)").Order("id ASC").First(&key).Error
	if err == nil {
		a.Core.DB.Create(&model.UserAPIKey{UserID: userID, APIKeyID: key.ID, AssignTime: time.Now()})
	}
}

func (a *AuthService) SendResetCode(username, email string) (map[string]any, error) {
	var user model.User
	if err := a.Core.DB.Where("username = ? AND email = ?", username, email).First(&user).Error; err != nil {
		return nil, NewAppError(400, "用户名与邮箱不匹配")
	}
	return a.SendEmailCode(email, "reset_password")
}

func (a *AuthService) ResetPassword(req model.ResetPasswordRequest) error {
	code := req.Code
	if code == "" {
		code = req.EmailCode
	}
	// The legacy Vue form only submits username/code/password. Resolve the
	// account email from the username so the reset flow keeps working.
	if strings.TrimSpace(req.Email) == "" {
		var user model.User
		if err := a.Core.DB.Where("username = ?", req.Username).First(&user).Error; err != nil || user.Email == "" {
			return NewAppError(400, "用户不存在或未绑定邮箱")
		}
		req.Email = string(user.Email)
	}
	if err := a.verifyCode(req.Email, code, "reset_password"); err != nil {
		return err
	}
	newPassword := req.NewPassword
	if newPassword == "" {
		newPassword = req.Password
	}
	if len(newPassword) < 6 {
		return NewAppError(400, "新密码长度不能少于6位")
	}
	hash, err := util.HashPassword(newPassword)
	if err != nil {
		return err
	}
	var user model.User
	if err := a.Core.DB.Where("username = ? AND email = ?", req.Username, req.Email).First(&user).Error; err != nil {
		return NewAppError(400, "用户不存在")
	}
	a.Core.DB.Model(&user).Updates(map[string]any{
		"password":      hash,
		"token_version": gorm.Expr("token_version + 1"),
		"access_token":  "",
		"refresh_token": "",
	})
	a.Core.DB.Where("email = ? AND type = ?", req.Email, "reset_password").Delete(&model.VerificationCode{})
	return nil
}

func (a *AuthService) TotpSetup(id uint, role string) (map[string]any, error) {
	if role != "admin" {
		return nil, NewAppError(501, "用户暂不支持 TOTP")
	}
	var admin model.Admin
	if err := a.Core.DB.First(&admin, id).Error; err != nil {
		return nil, NewAppError(404, "管理员不存在")
	}
	if admin.TotpEnabled {
		return nil, NewAppError(400, "双重验证已启用，请先禁用后再重新设置")
	}
	// The pending secret is returned to the client but deliberately not
	// persisted: it only becomes active after a valid code is verified.
	secret := util.GenerateTOTPSecret()
	return map[string]any{"secret": secret, "qrCode": util.TOTPQRCodeDataURI(secret, admin.Username, "XXG-KAMI")}, nil
}

func (a *AuthService) TotpEnable(id uint, role, secret, code string) error {
	if role != "admin" {
		return NewAppError(501, "用户暂不支持 TOTP")
	}
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(code) == "" {
		return NewAppError(400, "密钥和验证码不能为空")
	}
	var admin model.Admin
	if err := a.Core.DB.First(&admin, id).Error; err != nil {
		return NewAppError(404, "管理员不存在")
	}
	if admin.TotpEnabled {
		return NewAppError(400, "双重验证已启用")
	}
	if !util.VerifyTOTP(secret, code) {
		return NewAppError(400, "验证码错误")
	}
	return a.Core.DB.Model(&admin).Updates(map[string]any{"totp_secret": secret, "totp_enabled": true}).Error
}

// TotpDisable disables TOTP only after the caller proves account ownership
// with either the current password or a valid authenticator code.
func (a *AuthService) TotpDisable(id uint, role, password, code string) error {
	if role != "admin" {
		return NewAppError(501, "用户暂不支持 TOTP")
	}
	if strings.TrimSpace(password) == "" && strings.TrimSpace(code) == "" {
		return NewAppError(400, "请输入当前密码或动态验证码")
	}
	var admin model.Admin
	if err := a.Core.DB.First(&admin, id).Error; err != nil {
		return NewAppError(404, "管理员不存在")
	}
	if !admin.TotpEnabled {
		return nil
	}
	passwordOK := password != "" && util.VerifyPassword(password, admin.Password)
	codeOK := code != "" && util.VerifyTOTP(admin.TotpSecret, code)
	if !passwordOK && !codeOK {
		return NewAppError(403, "密码或动态验证码错误")
	}
	return a.Core.DB.Model(&admin).Updates(map[string]any{"totp_enabled": false, "totp_secret": ""}).Error
}

// GenerateBindToken returns a short-lived social bind token (stored in memory
// for this single instance; Redis can be enabled later without changing API).
func (a *AuthService) GenerateBindToken(userID uint) string {
	token := util.RandomHex(16)
	settings := &SettingsService{Core: a.Core}
	_ = settings.Set(fmt.Sprintf("bind_token:%d", userID), token+"|"+time.Now().Add(5*time.Minute).Format(time.RFC3339))
	return token
}

func (a *AuthService) ValidateBindToken(userID uint, token string) bool {
	settings := &SettingsService{Core: a.Core}
	raw := settings.Get(fmt.Sprintf("bind_token:%d", userID), "")
	parts := strings.SplitN(raw, "|", 2)
	if len(parts) != 2 || parts[0] != token {
		return false
	}
	expire, err := time.Parse(time.RFC3339, parts[1])
	if err != nil || time.Now().After(expire) {
		return false
	}
	_ = settings.Set(fmt.Sprintf("bind_token:%d", userID), "")
	return true
}

func (a *AuthService) SendRecoveryCode(username string) (map[string]any, error) {
	var admin model.Admin
	if err := a.Core.DB.Where("username = ?", username).First(&admin).Error; err != nil || admin.Email == "" {
		return nil, NewAppError(400, "管理员不存在或未绑定邮箱")
	}
	return a.SendEmailCode(admin.Email, "totp_recovery")
}

func (a *AuthService) DisableTotpByRecovery(username, code string) error {
	var admin model.Admin
	if err := a.Core.DB.Where("username = ?", username).First(&admin).Error; err != nil {
		return NewAppError(400, "管理员不存在")
	}
	if err := a.verifyCode(admin.Email, code, "totp_recovery"); err != nil {
		return err
	}
	return a.Core.DB.Model(&admin).Updates(map[string]any{"totp_enabled": false, "totp_secret": ""}).Error
}

// Sessions lists active sessions for the user.
func (a *AuthService) Sessions(userID uint) []model.UserSession {
	var rows []model.UserSession
	a.Core.DB.Where("user_id = ? AND expires_at > ?", userID, time.Now()).Order("last_activity DESC").Find(&rows)
	return rows
}

func (a *AuthService) RevokeSession(userID, sessionID uint) error {
	return a.Core.DB.Transaction(func(tx *gorm.DB) error {
		var session model.UserSession
		if err := tx.Where("id = ? AND user_id = ?", sessionID, userID).First(&session).Error; err != nil {
			return NewAppError(404, "会话不存在")
		}
		if err := tx.Delete(&model.UserSession{}, session.ID).Error; err != nil {
			return err
		}
		// The user has a single refresh token shared by all sessions. Clearing
		// it on revocation makes every outstanding refresh token unusable;
		// access tokens still expire naturally.
		return tx.Model(&model.User{}).Where("id = ?", userID).
			Updates(map[string]any{"access_token": "", "refresh_token": ""}).Error
	})
}

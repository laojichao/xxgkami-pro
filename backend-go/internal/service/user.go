package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"

	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/util"
)

type UserService struct{ Core *Core }

func NewUserService(core *Core) *UserService { return &UserService{Core: core} }

type ProfileResponse struct {
	ID          uint   `json:"id"`
	Username    string `json:"username"`
	Nickname    string `json:"nickname"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
	Avatar      string `json:"avatar"`
	CreateTime  any    `json:"createTime"`
	HasPassword bool   `json:"hasPassword"`
}

func (s *UserService) GetProfile(userID uint) (*ProfileResponse, error) {
	var user model.User
	if err := s.Core.DB.First(&user, userID).Error; err != nil {
		return nil, NewAppError(404, "用户不存在")
	}
	return &ProfileResponse{ID: user.ID, Username: user.Username, Nickname: user.Nickname, Email: string(user.Email),
		Phone: user.Phone, Avatar: user.Avatar, CreateTime: user.CreateTime, HasPassword: user.Password != ""}, nil
}

func (s *UserService) UpdateProfile(userID uint, req model.UpdateProfileRequest) error {
	var user model.User
	if err := s.Core.DB.First(&user, userID).Error; err != nil {
		return NewAppError(404, "用户不存在")
	}
	if req.Email != "" && req.Email != string(user.Email) {
		var count int64
		s.Core.DB.Model(&model.User{}).Where("email = ? AND id <> ?", req.Email, userID).Count(&count)
		if count > 0 {
			return NewAppError(400, "邮箱已被使用")
		}
	}
	updates := map[string]any{"update_time": time.Now()}
	if req.Nickname != "" {
		updates["nickname"] = req.Nickname
	}
	if req.Email != "" {
		updates["email"] = req.Email
	}
	if req.Phone != "" {
		updates["phone"] = req.Phone
	}
	if req.Avatar != "" {
		updates["avatar"] = req.Avatar
	}
	return s.Core.DB.Model(&user).Updates(updates).Error
}

func (s *UserService) ChangePassword(userID uint, oldPassword, newPassword string) error {
	var user model.User
	if err := s.Core.DB.First(&user, userID).Error; err != nil {
		return NewAppError(404, "用户不存在")
	}
	if user.Password != "" && !util.VerifyPassword(oldPassword, user.Password) {
		return NewAppError(400, "旧密码错误")
	}
	if len(newPassword) < 6 {
		return NewAppError(400, "新密码长度不能少于6位")
	}
	hash, err := util.HashPassword(newPassword)
	if err != nil {
		return err
	}
	return s.Core.DB.Model(&user).Updates(map[string]any{
		"password":      hash,
		"token_version": gorm.Expr("token_version + 1"),
		"access_token":  "",
		"refresh_token": "",
	}).Error
}

func (s *UserService) SocialBindings(userID uint) []model.SocialUser {
	var rows []model.SocialUser
	s.Core.DB.Where("user_id = ?", userID).Find(&rows)
	return rows
}

func (s *UserService) BindSocial(userID uint, token string) error {
	claims, err := s.Core.JWT.Parse(token)
	if err != nil {
		return NewAppError(400, "绑定令牌无效或已过期")
	}
	socialUID := util.ClaimString(claims, "socialUid")
	socialType := util.ClaimString(claims, "socialType")
	if socialUID == "" || socialType == "" {
		return NewAppError(400, "绑定令牌缺少社交账号信息")
	}
	if boundUID := util.ClaimInt(claims, "bindUserId"); boundUID > 0 && uint(boundUID) != userID {
		return NewAppError(403, "绑定令牌不属于当前用户")
	}
	var count int64
	s.Core.DB.Model(&model.SocialUser{}).Where("social_uid = ? AND social_type = ? AND user_id <> ?", socialUID, socialType, userID).Count(&count)
	if count > 0 {
		return NewAppError(400, "该账号已被其他用户绑定")
	}
	s.Core.DB.Where("user_id = ? AND social_type = ?", userID, socialType).Delete(&model.SocialUser{})
	return s.Core.DB.Create(&model.SocialUser{UserID: userID, SocialUID: socialUID, SocialType: socialType, CreateTime: time.Now()}).Error
}

func (s *UserService) UnbindSocial(userID uint, socialType string) error {
	return s.Core.DB.Where("user_id = ? AND social_type = ?", userID, socialType).Delete(&model.SocialUser{}).Error
}

func (s *UserService) SaveAvatar(userID uint, filename string, data []byte) (string, error) {
	info, err := util.ValidateImage(data)
	if err != nil {
		return "", NewAppError(400, err.Error())
	}
	dir := filepath.Join(s.Core.Cfg.UploadDir, "avatars")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := util.NewUUID() + info.Ext
	fullPath := filepath.Join(dir, name)
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		return "", err
	}
	var user model.User
	if err := s.Core.DB.First(&user, userID).Error; err != nil {
		_ = os.Remove(fullPath)
		return "", err
	}
	url := "/uploads/avatars/" + name
	if err := s.Core.DB.Model(&model.User{}).Where("id = ?", userID).Update("avatar", url).Error; err != nil {
		_ = os.Remove(fullPath)
		return "", err
	}
	if strings.HasPrefix(user.Avatar, "/uploads/avatars/") {
		old := filepath.Base(filepath.Clean(user.Avatar))
		if old != "" && old != filepath.Base(fullPath) {
			_ = os.Remove(filepath.Join(dir, old))
		}
	}
	return url, nil
}

// GetUserList returns a paginated user list with passwords removed.
func (s *UserService) GetUserList(page, size int, keyword string) ([]model.User, int64) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 10
	}
	q := s.Core.DB.Model(&model.User{})
	if keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("username LIKE ? OR email LIKE ? OR nickname LIKE ?", like, like, like)
	}
	var total int64
	q.Count(&total)
	var users []model.User
	q.Order("create_time DESC").Offset((page - 1) * size).Limit(size).Find(&users)
	for i := range users {
		users[i].Password = ""
	}
	return users, total
}

func (s *UserService) CreateUser(req model.AdminUserRequest) (*model.User, error) {
	if strings.TrimSpace(req.Username) == "" {
		return nil, NewAppError(400, "用户名不能为空")
	}
	var count int64
	s.Core.DB.Model(&model.User{}).Where("username = ?", req.Username).Count(&count)
	if count > 0 {
		return nil, NewAppError(400, "用户名已存在")
	}
	if req.Email != "" {
		s.Core.DB.Model(&model.User{}).Where("email = ?", req.Email).Count(&count)
		if count > 0 {
			return nil, NewAppError(400, "邮箱已被注册")
		}
	}
	if strings.TrimSpace(req.Password) == "" {
		return nil, NewAppError(400, "密码不能为空")
	}
	if len(req.Password) < 6 {
		return nil, NewAppError(400, "密码长度不能少于 6 位")
	}
	hash, err := util.HashPassword(req.Password)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	user := model.User{Username: req.Username, Email: model.NullableString(req.Email), Password: hash, Nickname: req.Nickname,
		Phone: req.Phone, Status: 1, EmailVerified: 1, RegisterIP: "admin", CreateTime: &now, UpdateTime: &now}
	create := s.Core.DB
	if user.Email == "" {
		create = create.Omit("email")
	}
	if err := create.Create(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (s *UserService) UpdateUser(id uint, req model.AdminUserRequest) error {
	var user model.User
	if err := s.Core.DB.First(&user, id).Error; err != nil {
		return NewAppError(404, "用户不存在")
	}
	if req.Username != "" && req.Username != user.Username {
		var count int64
		s.Core.DB.Model(&model.User{}).Where("username = ? AND id <> ?", req.Username, id).Count(&count)
		if count > 0 {
			return NewAppError(400, "用户名已存在")
		}
	}
	if req.Email != "" && req.Email != string(user.Email) {
		var count int64
		s.Core.DB.Model(&model.User{}).Where("email = ? AND id <> ?", req.Email, id).Count(&count)
		if count > 0 {
			return NewAppError(400, "邮箱已被使用")
		}
	}
	updates := map[string]any{"update_time": time.Now()}
	if req.Status != nil {
		if *req.Status != 0 && *req.Status != 1 {
			return NewAppError(400, "用户状态不正确")
		}
		updates["status"] = *req.Status
	}
	if req.Username != "" {
		updates["username"] = req.Username
	}
	if req.Email != "" {
		updates["email"] = req.Email
	}
	if req.Nickname != "" {
		updates["nickname"] = req.Nickname
	}
	if req.Phone != "" {
		updates["phone"] = req.Phone
	}
	if req.Password != "" {
		if len(req.Password) < 6 {
			return NewAppError(400, "密码长度不能少于6位")
		}
		hash, err := util.HashPassword(req.Password)
		if err != nil {
			return NewAppError(400, "密码不符合要求")
		}
		updates["password"] = hash
		updates["token_version"] = gorm.Expr("token_version + 1")
		updates["access_token"] = ""
		updates["refresh_token"] = ""
	}
	if req.Status != nil && *req.Status != 1 {
		updates["token_version"] = gorm.Expr("token_version + 1")
		updates["access_token"] = ""
		updates["refresh_token"] = ""
	}
	return s.Core.DB.Model(&user).Updates(updates).Error
}

func (s *UserService) DeleteUser(id uint) error {
	if err := s.Core.DB.First(&model.User{}, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NewAppError(404, "用户不存在")
		}
		return err
	}
	// Retention-first cascade: disable the user's cards and cancel pending
	// orders instead of hard-deleting financial/audit records. The login
	// artifacts are removed in the same transaction as the account row.
	return s.Core.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Card{}).Where("creator_type = ? AND creator_id = ?", "user", id).
			Update("status", 2).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Order{}).Where("user_id = ? AND status = ?", id, "pending").
			Updates(map[string]any{"status": "cancelled", "update_time": time.Now()}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.UserSession{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.UserAPIKey{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.SocialUser{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.User{}, id).Error
	})
}

func (s *UserService) UpdateStatus(id uint, status int) error {
	if status != 0 && status != 1 {
		return NewAppError(400, "用户状态不正确")
	}
	updates := map[string]any{"status": status}
	if status != 1 {
		updates["token_version"] = gorm.Expr("token_version + 1")
		updates["access_token"] = ""
		updates["refresh_token"] = ""
	}
	return s.Core.DB.Model(&model.User{}).Where("id = ?", id).Updates(updates).Error
}

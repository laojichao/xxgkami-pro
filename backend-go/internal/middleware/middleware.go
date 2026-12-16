package middleware

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"xxgkami/backend/internal/i18n"
	"xxgkami/backend/internal/model"
	"xxgkami/backend/internal/service"
	"xxgkami/backend/internal/util"
)

// CORS allows only configured origins. A wildcard allows non-credentialed
// cross-origin reads; credentialed requests require an exact origin match.
func CORS(origins []string) gin.HandlerFunc {
	allowAll := false
	allowed := make(map[string]struct{}, len(origins))
	for _, o := range origins {
		o = strings.TrimSpace(strings.TrimRight(o, "/"))
		if o == "" {
			continue
		}
		if o == "*" {
			allowAll = true
			continue
		}
		allowed[o] = struct{}{}
	}
	return func(c *gin.Context) {
		origin := strings.TrimRight(c.GetHeader("Origin"), "/")
		if origin != "" {
			c.Writer.Header().Add("Vary", "Origin")
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Access-Control-Allow-Credentials", "true")
			} else if allowAll {
				c.Header("Access-Control-Allow-Origin", "*")
			}
			c.Header("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS,HEAD")
			c.Header("Access-Control-Allow-Headers", "Authorization,Content-Type,X-API-KEY,X-Requested-With")
			c.Header("Access-Control-Expose-Headers", "Content-Length,Content-Type")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// OptionalAuth parses a Bearer token when present and stores identity in the
// context. It never rejects the request; individual routes require auth.
func OptionalAuth(core *service.Core) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if strings.HasPrefix(header, "Bearer ") {
			if claims, err := core.JWT.Parse(strings.TrimPrefix(header, "Bearer ")); err == nil && util.ClaimString(claims, "type") == "access" {
				c.Set("claims", claims)
				c.Set("userID", util.ClaimInt(claims, "id"))
				c.Set("username", util.ClaimString(claims, "sub"))
				c.Set("role", util.ClaimString(claims, "role"))
			}
		}
		c.Next()
	}
}

// SessionVersion rejects access tokens whose token_version no longer matches
// the database row. Logout, password changes and account disabling bump the
// version, so stateless JWTs can be revoked immediately instead of remaining
// usable until their expiration.
func SessionVersion(core *service.Core) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := c.Get("claims")
		if !ok {
			c.Next()
			return
		}
		claims, ok := raw.(util.JWTClaims)
		if !ok {
			c.Next()
			return
		}
		id := util.ClaimInt(claims, "id")
		role := util.ClaimString(claims, "role")
		if id <= 0 {
			c.Next()
			return
		}
		var version int
		switch role {
		case "admin":
			var admin model.Admin
			if err := core.DB.Select("token_version").Where("id = ?", id).First(&admin).Error; err != nil {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "登录状态已失效，请重新登录"})
				return
			}
			version = admin.TokenVersion
		case "user":
			var user model.User
			if err := core.DB.Select("token_version", "status").Where("id = ?", id).First(&user).Error; err != nil || user.Status != 1 {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "登录状态已失效，请重新登录"})
				return
			}
			version = user.TokenVersion
		default:
			c.Next()
			return
		}
		if util.ClaimInt(claims, "ver") != version {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "登录状态已失效，请重新登录"})
			return
		}
		c.Next()
	}
}

// RequireRole rejects requests without a valid access token of the given role.
func RequireRole(core *service.Core, roles ...string) gin.HandlerFunc {
	allowed := make(map[string]bool, len(roles))
	for _, r := range roles {
		allowed[r] = true
	}
	return func(c *gin.Context) {
		claims, ok := c.Get("claims")
		if !ok {
			unauthorized(c)
			return
		}
		cm, ok := claims.(util.JWTClaims)
		if !ok {
			unauthorized(c)
			return
		}
		if util.ClaimString(cm, "type") != "access" {
			unauthorized(c)
			return
		}
		role := util.ClaimString(cm, "role")
		if len(allowed) > 0 && !allowed[role] {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "无权限执行此操作", "success": false})
			return
		}
		c.Next()
	}
}

func unauthorized(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "Unauthorized: Login required or token expired", "success": false})
}

// RequireSuperAdmin checks the administrator's role in the database rather
// than trusting the JWT role. Admin login tokens historically carry the
// generic "admin" role, so sensitive wallet operations need an authoritative
// super_admin check (and role changes take effect immediately).
func RequireSuperAdmin(core *service.Core) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := c.Get("claims")
		if !ok {
			unauthorized(c)
			return
		}
		cm, ok := claims.(util.JWTClaims)
		if !ok || util.ClaimString(cm, "type") != "access" {
			unauthorized(c)
			return
		}
		id := util.ClaimInt(cm, "id")
		if id <= 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "无权限执行此操作", "success": false})
			return
		}
		var admin model.Admin
		err := core.DB.Select("id", "role").First(&admin, uint(id)).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && admin.Role != "super_admin") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "无权限执行此操作", "success": false})
			return
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "权限校验失败，请稍后重试", "success": false})
			return
		}
		c.Next()
	}
}

// RateLimit is a lightweight fixed-window limiter for public API endpoints.
type bucket struct {
	count int
	reset time.Time
}

func RateLimit(limit int, window time.Duration) gin.HandlerFunc {
	var mu sync.Mutex
	buckets := map[string]*bucket{}
	return func(c *gin.Context) {
		key := c.ClientIP()
		mu.Lock()
		now := time.Now()
		if len(buckets) > 4096 {
			for k, v := range buckets {
				if now.After(v.reset) {
					delete(buckets, k)
				}
			}
		}
		b, exists := buckets[key]
		if !exists || now.After(b.reset) {
			b = &bucket{count: 0, reset: now.Add(window)}
			buckets[key] = b
		}
		b.count++
		limited := b.count > limit
		mu.Unlock()
		if limited {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"success": false, "message": "请求过于频繁，请稍后再试", "code": 429})
			return
		}
		c.Next()
	}
}

// BodyLimit caps request bodies. Upload paths get a larger, separately
// configured allowance so ordinary JSON requests stay small.
func BodyLimit(maxBytes, uploadMaxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := maxBytes
		path := strings.ToLower(c.Request.URL.Path)
		if strings.Contains(path, "/upload") || strings.Contains(path, "/avatar") {
			if uploadMaxBytes > 0 {
				limit = uploadMaxBytes
			}
		}
		if limit > 0 {
			if c.Request.ContentLength > limit {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "请求体过大", "code": 413})
				return
			}
			if c.Request.Body != nil {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
			}
		}
		c.Next()
	}
}

// Metrics records request counts for the system monitor.
func Metrics(monitor *service.MonitorService) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if monitor != nil {
			monitor.Record(time.Since(start))
			if c.Writer.Status() >= 500 {
				monitor.RecordError()
			}
		}
	}
}

// I18n sets the response language from ?lang or Accept-Language.
func I18n(core *service.Core) gin.HandlerFunc {
	return func(c *gin.Context) {
		lang := c.Query("lang")
		if lang == "" {
			lang = c.GetHeader("X-Lang")
		}
		if lang == "" {
			lang = c.GetHeader("Accept-Language")
		}
		c.Set("lang", i18n.Normalize(lang))
		c.Next()
	}
}

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AuthSession struct {
	TokenHash string    `gorm:"primaryKey;size:64" json:"-"`
	UserID    uint      `gorm:"not null;index" json:"-"`
	ExpiresAt time.Time `gorm:"not null;index" json:"-"`
	CreatedAt time.Time `gorm:"autoCreateTime" json:"-"`
}

type AuthHandler struct {
	DB *gorm.DB
}

type loginAttempt struct {
	count int
	until time.Time
}

func loginRateLimit() gin.HandlerFunc {
	var mu sync.Mutex
	var nextSweep time.Time
	attempts := make(map[string]loginAttempt)
	return func(c *gin.Context) {
		now := time.Now()
		mu.Lock()
		if !now.Before(nextSweep) {
			for key, attempt := range attempts {
				if !now.Before(attempt.until) {
					delete(attempts, key)
				}
			}
			nextSweep = now.Add(time.Minute)
		}
		key := c.ClientIP()
		attempt, exists := attempts[key]
		if exists && !now.Before(attempt.until) {
			delete(attempts, key)
			exists = false
		}
		if !exists && len(attempts) >= 10000 {
			mu.Unlock()
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "มีคำขอเข้าสู่ระบบมากเกินไป กรุณาลองอีกครั้ง"})
			return
		}
		if !exists {
			attempt.until = now.Add(time.Minute)
		}
		attempt.count++
		attempts[key] = attempt
		mu.Unlock()
		if attempt.count > 10 {
			c.Header("Retry-After", "60")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "มีคำขอเข้าสู่ระบบมากเกินไป กรุณาลองอีกครั้ง"})
			return
		}
		c.Next()
	}
}

func verifyPassword(encoded, password string) bool {
	if strings.HasPrefix(encoded, "$2") {
		return bcrypt.CompareHashAndPassword([]byte(encoded), []byte(password)) == nil
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != "v=19" || parts[3] != "m=19456,t=2,p=1" {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		return false
	}
	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(hash) != 32 {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
	return subtle.ConstantTimeCompare(hash, actual) == 1
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (h *AuthHandler) Login(c *gin.Context) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	bindErr := c.ShouldBindJSON(&input)
	username := strings.TrimSpace(input.Username)
	if username != "" && utf8.RuneCountInString(username) <= 100 {
		c.Set("auditLoginUsername", username)
	}
	if bindErr != nil ||
		strings.TrimSpace(input.Username) == "" || utf8.RuneCountInString(strings.TrimSpace(input.Username)) > 100 ||
		!validPassword(input.Password) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "กรุณาระบุชื่อผู้ใช้และรหัสผ่าน"})
		return
	}
	if err := h.DB.Where("expires_at <= ?", time.Now()).Delete(&AuthSession{}).Error; err != nil {
		log.Printf("expired session cleanup failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถเข้าสู่ระบบได้"})
		return
	}
	tx := h.DB.Begin()
	if tx.Error != nil {
		log.Printf("login transaction failed: %v", tx.Error)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถเข้าสู่ระบบได้"})
		return
	}
	defer tx.Rollback()
	var user User
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("username = ?", strings.TrimSpace(input.Username)).First(&user).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Printf("login user lookup failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถเข้าสู่ระบบได้"})
		return
	}
	encoded := "$argon2id$v=19$m=19456,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if user.PasswordHash != nil {
		encoded = *user.PasswordHash
	}
	passwordMatches := verifyPassword(encoded, input.Password)
	if err != nil || !user.IsActive || user.PasswordHash == nil || !passwordMatches {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "ชื่อผู้ใช้หรือรหัสผ่านไม่ถูกต้อง หรือบัญชีถูกระงับ"})
		return
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		log.Printf("login token generation failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถสร้างเซสชันได้"})
		return
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	session := AuthSession{TokenHash: tokenHash(token), UserID: user.ID, ExpiresAt: time.Now().Add(8 * time.Hour)}
	if err := tx.Create(&session).Error; err != nil {
		log.Printf("login session creation failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถสร้างเซสชันได้"})
		return
	}
	if err := tx.Commit().Error; err != nil {
		log.Printf("login transaction commit failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถสร้างเซสชันได้"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Set("auditUser", user)
	c.JSON(http.StatusOK, gin.H{"token": token, "user": user})
}

func lookupAuthenticatedUser(c *gin.Context, db *gorm.DB) (User, int, string) {
	var user User
	header := strings.Fields(c.GetHeader("Authorization"))
	if len(header) != 2 || !strings.EqualFold(header[0], "Bearer") || len(header[1]) != 43 {
		return user, http.StatusUnauthorized, "กรุณาเข้าสู่ระบบ"
	}
	var session AuthSession
	err := db.Where("token_hash = ? AND expires_at > ?", tokenHash(header[1]), time.Now()).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return user, http.StatusUnauthorized, "เซสชันหมดอายุ กรุณาเข้าสู่ระบบอีกครั้ง"
	}
	if err != nil {
		log.Printf("session lookup failed: %v", err)
		return user, http.StatusInternalServerError, "ไม่สามารถตรวจสอบเซสชันได้"
	}
	err = db.First(&user, session.UserID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !user.IsActive) {
		return User{}, http.StatusUnauthorized, "บัญชีผู้ใช้ไม่พร้อมใช้งาน"
	}
	if err != nil {
		log.Printf("session user lookup failed: %v", err)
		return User{}, http.StatusInternalServerError, "ไม่สามารถตรวจสอบผู้ใช้งานได้"
	}
	return user, 0, ""
}

func authenticatedUser(c *gin.Context, db *gorm.DB) (User, bool) {
	user, status, message := lookupAuthenticatedUser(c, db)
	if status != 0 {
		c.JSON(status, gin.H{"error": message})
		return User{}, false
	}
	c.Set("auditUser", user)
	return user, true
}

func requireAdministrator(c *gin.Context, db *gorm.DB) bool {
	user, ok := authenticatedUser(c, db)
	if !ok {
		return false
	}
	if user.Role != "Administrator" {
		c.JSON(http.StatusForbidden, gin.H{"error": "เฉพาะ Administrator เท่านั้นที่สามารถดำเนินการได้"})
		return false
	}
	return true
}

func administratorOnly(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requireAdministrator(c, db) {
			c.Abort()
			return
		}
		c.Next()
	}
}

func (h *AuthHandler) CurrentUser(c *gin.Context) {
	user, ok := authenticatedUser(c, h.DB)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, user)
}

func (h *AuthHandler) Logout(c *gin.Context) {
	if _, ok := authenticatedUser(c, h.DB); !ok {
		return
	}
	token := strings.Fields(c.GetHeader("Authorization"))[1]
	if err := h.DB.Delete(&AuthSession{}, "token_hash = ?", tokenHash(token)).Error; err != nil {
		log.Printf("logout session deletion failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถออกจากระบบได้"})
		return
	}
	c.Status(http.StatusNoContent)
}

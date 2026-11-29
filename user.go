package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/argon2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type UserHandler struct {
	DB *gorm.DB
}

var errLastAdministrator = errors.New("cannot disable the last administrator")

type userInput struct {
	Username string `json:"username"`
	FullName string `json:"fullName"`
	Role     string `json:"role"`
	IsActive *bool  `json:"isActive"`
	Password string `json:"password"`
}

func bindUser(c *gin.Context, requirePassword bool) (userInput, bool) {
	var input userInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ข้อมูลผู้ใช้งานไม่ถูกต้อง"})
		return input, false
	}
	input.Username = strings.TrimSpace(input.Username)
	input.FullName = strings.TrimSpace(input.FullName)
	if input.Username == "" || utf8.RuneCountInString(input.Username) > 100 ||
		input.FullName == "" || utf8.RuneCountInString(input.FullName) > 200 ||
		(input.Role != "Administrator" && input.Role != "Technician") || input.IsActive == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "กรุณาระบุชื่อผู้ใช้ ชื่อ-นามสกุล บทบาท และสถานะให้ถูกต้อง"})
		return input, false
	}
	if requirePassword && !validPassword(input.Password) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "กรุณาระบุรหัสผ่านที่ไม่ว่างและมีความยาวไม่เกิน 72 ไบต์"})
		return input, false
	}
	return input, true
}

func validPassword(password string) bool {
	return strings.TrimSpace(password) != "" && len(password) <= 72
}

func hashPassword(c *gin.Context, password string) (string, bool) {
	const memory, iterations, parallelism, keyLength = 19 * 1024, 2, 1, 32
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		log.Printf("password salt generation failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถบันทึกรหัสผ่านได้"})
		return "", false
	}
	hash := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, keyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memory, iterations, parallelism,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash)), true
}

func userID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "รหัสผู้ใช้งานไม่ถูกต้อง"})
		return 0, false
	}
	return id, true
}

func userDatabaseError(c *gin.Context, err error) {
	var mysqlError *mysql.MySQLError
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "ไม่พบผู้ใช้งาน"})
	case errors.As(err, &mysqlError) && mysqlError.Number == 1062:
		c.JSON(http.StatusConflict, gin.H{"error": "ชื่อผู้ใช้นี้มีอยู่แล้ว"})
	default:
		log.Printf("user database operation failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถจัดการข้อมูลผู้ใช้งานได้"})
	}
}

func (h *UserHandler) GetUsers(c *gin.Context) {
	users := make([]User, 0)
	if err := h.DB.Order("username").Find(&users).Error; err != nil {
		userDatabaseError(c, err)
		return
	}
	c.JSON(http.StatusOK, users)
}

func (h *UserHandler) GetUser(c *gin.Context) {
	id, ok := userID(c)
	if !ok {
		return
	}
	var user User
	if err := h.DB.First(&user, id).Error; err != nil {
		userDatabaseError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

func (h *UserHandler) CreateUser(c *gin.Context) {
	input, ok := bindUser(c, true)
	if !ok {
		return
	}
	hash, ok := hashPassword(c, input.Password)
	if !ok {
		return
	}
	user := User{Username: input.Username, FullName: input.FullName, Role: input.Role, IsActive: *input.IsActive, PasswordHash: &hash}
	if err := h.DB.Create(&user).Error; err != nil {
		userDatabaseError(c, err)
		return
	}
	c.JSON(http.StatusCreated, user)
}

func (h *UserHandler) UpdateUser(c *gin.Context) {
	id, ok := userID(c)
	if !ok {
		return
	}
	input, ok := bindUser(c, false)
	if !ok {
		return
	}
	updates := map[string]any{
		"username": input.Username, "full_name": input.FullName, "role": input.Role, "is_active": *input.IsActive,
	}
	var user User
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var administrators []User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("role = ? AND is_active = ?", "Administrator", true).Order("id").Find(&administrators).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
			return err
		}
		if user.Role == "Administrator" && user.IsActive &&
			(input.Role != "Administrator" || !*input.IsActive) && len(administrators) <= 1 {
			return errLastAdministrator
		}
		return tx.Model(&user).Updates(updates).Error
	})
	if errors.Is(err, errLastAdministrator) {
		c.JSON(http.StatusConflict, gin.H{"error": "ต้องมี Administrator ที่เปิดใช้งานอย่างน้อยหนึ่งคน"})
		return
	}
	if err != nil {
		userDatabaseError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

func (h *UserHandler) ChangePassword(c *gin.Context) {
	id, ok := userID(c)
	if !ok {
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || !validPassword(input.Password) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "กรุณาระบุรหัสผ่านที่ไม่ว่างและมีความยาวไม่เกิน 72 ไบต์"})
		return
	}
	var user User
	if err := h.DB.First(&user, id).Error; err != nil {
		userDatabaseError(c, err)
		return
	}
	hash, ok := hashPassword(c, input.Password)
	if !ok {
		return
	}
	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&user).Update("password_hash", hash).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ?", user.ID).Delete(&AuthSession{}).Error
	}); err != nil {
		userDatabaseError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "เปลี่ยนรหัสผ่านสำเร็จ"})
}

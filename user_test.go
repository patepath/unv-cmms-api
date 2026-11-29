package main

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func userTestRouter(db *gorm.DB) *gin.Engine {
	handler := &UserHandler{DB: db}
	router := gin.New()
	router.GET("/users", handler.GetUsers)
	router.GET("/users/:id", handler.GetUser)
	router.POST("/users", handler.CreateUser)
	router.PUT("/users/:id", handler.UpdateUser)
	router.PUT("/users/:id/password", handler.ChangePassword)
	return router
}

func TestUserRejectsInvalidPasswords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := userTestRouter(nil)
	for _, password := range []string{"", "   ", strings.Repeat("x", 73), strings.Repeat("ก", 25)} {
		body, err := json.Marshal(map[string]any{
			"username": "name", "fullName": "Name", "role": "Technician", "isActive": true, "password": password,
		})
		if err != nil {
			t.Fatal(err)
		}
		response := userTestRequest(router, http.MethodPost, "/users", string(body))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("create invalid password status=%d", response.Code)
		}
		body, err = json.Marshal(map[string]string{"password": password})
		if err != nil {
			t.Fatal(err)
		}
		response = userTestRequest(router, http.MethodPut, "/users/1/password", string(body))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("change invalid password status=%d", response.Code)
		}
	}
}

func TestPasswordHashIsNotSerialized(t *testing.T) {
	gin.SetMode(gin.TestMode)
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	hash, ok := hashPassword(context, "secret")
	if !ok || !testArgon2Password(t, hash, "secret") || testArgon2Password(t, hash, "wrong") {
		t.Fatal("password was not hashed correctly")
	}
	otherHash, ok := hashPassword(context, "secret")
	if !ok || hash == otherHash || !testArgon2Password(t, otherHash, "secret") {
		t.Fatal("password hashes must use unique salts")
	}
	body, err := json.Marshal(User{PasswordHash: &hash})
	if err != nil || strings.Contains(string(body), hash) || strings.Contains(string(body), "password") {
		t.Fatalf("password hash exposed: %s, error: %v", body, err)
	}
}

func testArgon2Password(t *testing.T, encoded, password string) bool {
	t.Helper()
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != "v=19" || parts[3] != "m=19456,t=2,p=1" {
		t.Fatalf("invalid Argon2id encoding: %q", encoded)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		t.Fatalf("invalid Argon2id salt: %v", err)
	}
	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(hash) != 32 {
		t.Fatalf("invalid Argon2id hash: %v", err)
	}
	actual := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
	return subtle.ConstantTimeCompare(hash, actual) == 1
}

func userTestRequest(router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func TestUserRejectsInvalidInput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := userTestRouter(nil)
	for _, body := range []string{
		`{"username":" ","fullName":"Name","role":"Technician","isActive":true}`,
		`{"username":"name","fullName":" ","role":"Technician","isActive":true}`,
		`{"username":"name","fullName":"Name","role":"Unknown","isActive":true}`,
		`{"username":"name","fullName":"Name","role":"Technician"}`,
	} {
		response := userTestRequest(router, http.MethodPost, "/users", body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d response=%s", body, response.Code, response.Body.String())
		}
	}
	response := userTestRequest(router, http.MethodGet, "/users/invalid", "")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d", response.Code)
	}
}

func TestUserMySQLIntegration(t *testing.T) {
	dsn := os.Getenv("CMMS_USER_TEST_DSN")
	if dsn == "" {
		t.Skip("CMMS_USER_TEST_DSN must point to an empty dedicated test database")
	}
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasTable(&User{}) || db.Migrator().HasTable(&AuthSession{}) {
		t.Fatal("test database must not contain users or auth sessions tables")
	}
	if err := db.AutoMigrate(&User{}, &AuthSession{}); err != nil {
		t.Fatal(err)
	}
	router := userTestRouter(db)
	response := userTestRequest(router, http.MethodGet, "/users", "")
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatalf("empty list status=%d body=%s", response.Code, response.Body.String())
	}
	body := `{"username":" operator ","fullName":" ชื่อ ทดสอบ ","role":"Technician","isActive":true,"password":"first-password"}`
	response = userTestRequest(router, http.MethodPost, "/users", body)
	var user User
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &user) != nil ||
		user.Username != "operator" || user.FullName != "ชื่อ ทดสอบ" || !user.IsActive {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	var stored User
	if err := db.First(&stored, user.ID).Error; err != nil || stored.PasswordHash == nil ||
		!testArgon2Password(t, *stored.PasswordHash, "first-password") {
		t.Fatalf("created password hash invalid: %v", err)
	}
	legacyHash, err := bcrypt.GenerateFromPassword([]byte("first-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&stored).Update("password_hash", string(legacyHash)).Error; err != nil {
		t.Fatal(err)
	}
	response = userTestRequest(router, http.MethodPost, "/users", body)
	if response.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d body=%s", response.Code, response.Body.String())
	}
	response = userTestRequest(router, http.MethodPut, "/users/1",
		`{"username":"operator","fullName":"ชื่อใหม่","role":"Administrator","isActive":false}`)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &user) != nil ||
		user.FullName != "ชื่อใหม่" || user.Role != "Administrator" || user.IsActive {
		t.Fatalf("update status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&stored, user.ID).Error; err != nil || stored.PasswordHash == nil ||
		*stored.PasswordHash != string(legacyHash) {
		t.Fatalf("ordinary update changed password: %v", err)
	}
	response = userTestRequest(router, http.MethodPut, "/users/1/password", `{"password":"new-password"}`)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "new-password") {
		t.Fatalf("password update status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&stored, user.ID).Error; err != nil || stored.PasswordHash == nil ||
		!testArgon2Password(t, *stored.PasswordHash, "new-password") {
		t.Fatalf("updated password hash invalid: %v", err)
	}
	response = userTestRequest(router, http.MethodPut, "/users/99/password", `{"password":"new-password"}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing password update status=%d", response.Code)
	}
	response = userTestRequest(router, http.MethodGet, "/users/1", "")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &user) != nil ||
		user.IsActive || user.Role != "Administrator" {
		t.Fatalf("get status=%d body=%s", response.Code, response.Body.String())
	}
	response = userTestRequest(router, http.MethodGet, "/users", "")
	var users []User
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &users) != nil || len(users) != 1 {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body.String())
	}
	response = userTestRequest(router, http.MethodPut, "/users/99",
		`{"username":"missing","fullName":"Name","role":"Technician","isActive":true}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing update status=%d body=%s", response.Code, response.Body.String())
	}
}

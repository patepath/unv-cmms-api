package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestVerifyPassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	hash, ok := hashPassword(c, "correct")
	if !ok || !verifyPassword(hash, "correct") || verifyPassword(hash, "incorrect") {
		t.Fatal("Argon2 password verification failed")
	}
	legacy, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.MinCost)
	if err != nil || !verifyPassword(string(legacy), "correct") || verifyPassword(string(legacy), "incorrect") {
		t.Fatal("bcrypt password verification failed")
	}
	if verifyPassword("$argon2id$v=19$m=999999,t=999,p=1$AAAA$AAAA", "correct") {
		t.Fatal("invalid Argon2 parameters accepted")
	}
}

func TestWorkOrderTechnicians(t *testing.T) {
	gin.SetMode(gin.TestMode)
	token := strings.Repeat("a", 43)
	for _, test := range []struct {
		name       string
		role       string
		active     bool
		useToken   bool
		dbError    bool
		wantStatus int
	}{
		{"anonymous", "", false, false, false, http.StatusUnauthorized},
		{"inactive", "Technician", false, true, false, http.StatusUnauthorized},
		{"technician", "Technician", true, true, false, http.StatusOK},
		{"administrator", "Administrator", true, true, false, http.StatusOK},
		{"database error", "Technician", true, true, true, http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := &recordTestDB{
				authUser:    &User{ID: 1, Username: "caller", Role: test.role, IsActive: test.active},
				authSession: &AuthSession{TokenHash: tokenHash(token), UserID: 1, ExpiresAt: time.Now().Add(time.Hour)},
				technician:  &User{ID: 2, Username: "tech", FullName: "Technician Name", IsActive: false},
			}
			if test.dbError {
				state.technicianError = errors.New("database unavailable")
			}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			router.GET("/technicians", (&WorkOrderHandler{DB: db}).GetTechnicians)
			request := httptest.NewRequest(http.MethodGet, "/technicians", nil)
			if test.useToken {
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if test.wantStatus == http.StatusOK {
				var technicians []workOrderTechnician
				if err := json.Unmarshal(response.Body.Bytes(), &technicians); err != nil ||
					len(technicians) != 1 || technicians[0].Username != "tech" || technicians[0].IsActive {
					t.Fatalf("technicians=%+v error=%v", technicians, err)
				}
				if len(state.technicianQueryArgs) != 1 || state.technicianQueryArgs[0].Value != "Technician" {
					t.Fatalf("technician query arguments=%v", state.technicianQueryArgs)
				}
				if response.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("technician list must not be cached")
				}
			}
		})
	}
}

func TestAdministratorServiceRecordClosure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	token := strings.Repeat("a", 43)
	for _, recordType := range []string{"OM", "PM"} {
		for _, test := range []struct {
			name       string
			method     string
			body       string
			role       string
			active     bool
			useToken   bool
			wantStatus int
		}{
			{"anonymous update", http.MethodPut, `{"isCompleted":true}`, "", false, false, 401},
			{"technician update", http.MethodPut, `{"isCompleted":true}`, "Technician", true, true, 403},
			{"technician update with other fields", http.MethodPut, `{"isCompleted":true,"recordType":"other","workLog":"changed"}`, "Technician", true, true, 403},
			{"inactive update", http.MethodPut, `{"isCompleted":true}`, "Administrator", false, true, 401},
			{"administrator update", http.MethodPut, `{"isCompleted":true}`, "Administrator", true, true, 200},
			{"open update", http.MethodPut, `{"workLog":"done"}`, "", false, false, 200},
			{"anonymous create completed", http.MethodPost, `{"assetId":1,"serviceDate":"2026-01-01T00:00:00Z","details":"job","isCompleted":true}`, "", false, false, 401},
			{"technician create completed", http.MethodPost, `{"assetId":1,"serviceDate":"2026-01-01T00:00:00Z","details":"job","isCompleted":true}`, "Technician", true, true, 403},
			{"administrator create completed", http.MethodPost, `{"assetId":1,"serviceDate":"2026-01-01T00:00:00Z","details":"job","isCompleted":true}`, "Administrator", true, true, 201},
		} {
			t.Run(recordType+"/"+test.name, func(t *testing.T) {
				state := &recordTestDB{
					recordType:  recordType,
					authUser:    &User{ID: 1, Username: "user", Role: test.role, IsActive: test.active},
					authSession: &AuthSession{TokenHash: tokenHash(token), UserID: 1, ExpiresAt: time.Now().Add(time.Hour)},
				}
				conn := sql.OpenDB(recordTestConnector{state})
				defer conn.Close()
				db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
					DisableAutomaticPing: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				router := gin.New()
				handler := &ServiceRecordHandler{DB: db}
				router.PUT("/records/:id", handler.UpdateServiceRecord)
				router.POST("/records", handler.CreateServiceRecord)
				path := "/records/5"
				body := test.body
				if test.method == http.MethodPost {
					path = "/records"
					body = strings.TrimSuffix(body, "}") + `,"recordType":"` + recordType + `"}`
				}
				request := httptest.NewRequest(test.method, path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				if test.useToken {
					request.Header.Set("Authorization", "Bearer "+token)
				}
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				if response.Code != test.wantStatus {
					t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
				}
				if test.wantStatus >= 400 && (state.writes != 0 || state.commits != 0) {
					t.Fatalf("unauthorized request wrote to database")
				}
				if test.wantStatus < 300 && strings.Contains(test.body, `"isCompleted":true`) &&
					!strings.Contains(response.Body.String(), `"completedAt":"`) {
					t.Fatalf("completed timestamp missing: %s", response.Body.String())
				}
			})
		}
	}
}

func TestLoginAndAdministratorWorkOrderClosure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	hash, ok := hashPassword(c, "correct")
	if !ok {
		t.Fatal("failed to prepare test password")
	}
	state := &recordTestDB{authUser: &User{
		ID: 1, Username: "admin", FullName: "Admin", Role: "Administrator",
		IsActive: true, PasswordHash: &hash,
	}}
	conn := sql.OpenDB(recordTestConnector{state})
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	auth := &AuthHandler{DB: db}
	router.POST("/auth/login", auth.Login)
	router.GET("/auth/me", auth.CurrentUser)
	router.DELETE("/auth/session", auth.Logout)
	router.PUT("/orders/:id", (&WorkOrderHandler{DB: db}).UpdateWorkOrder)
	router.POST("/orders", (&WorkOrderHandler{DB: db}).CreateWorkOrder)
	users := router.Group("/users", administratorOnly(db))
	users.PUT("/:id/password", (&UserHandler{DB: db}).ChangePassword)
	users.PUT("/:id", (&UserHandler{DB: db}).UpdateUser)
	router.GET("/admin", func(c *gin.Context) {
		if requireAdministrator(c, db) {
			c.Status(http.StatusNoContent)
		}
	})
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	for _, body := range []string{
		`{"username":"admin","password":"wrong"}`,
		`{"username":"missing","password":"correct"}`,
	} {
		response := call(http.MethodPost, "/auth/login", body, "")
		if response.Code != http.StatusUnauthorized || state.authSession != nil {
			t.Fatalf("invalid login status=%d body=%s", response.Code, response.Body.String())
		}
	}
	state.authUser.IsActive = false
	response := call(http.MethodPost, "/auth/login", `{"username":"admin","password":"correct"}`, "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("inactive login status=%d", response.Code)
	}
	state.authUser.IsActive = true
	response = call(http.MethodPost, "/auth/login", `{"username":"admin","password":"correct"}`, "")
	var loggedIn struct {
		Token string `json:"token"`
		User  User   `json:"user"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &loggedIn) != nil ||
		loggedIn.User.Role != "Administrator" || len(loggedIn.Token) != 43 || state.authSession == nil ||
		state.authSession.TokenHash != tokenHash(loggedIn.Token) || strings.Contains(response.Body.String(), hash) {
		t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login response must not be cached")
	}
	response = call(http.MethodPut, "/orders/5", `{"status":"Completed"}`, "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous close status=%d", response.Code)
	}
	response = call(http.MethodPost, "/orders", `{"title":"job","time":"09:00","scheduledDate":"2026-01-01","status":"Completed"}`, "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous completed create status=%d", response.Code)
	}
	response = call(http.MethodPut, "/users/1/password", `{"password":"new-password"}`, "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous password change status=%d", response.Code)
	}
	state.authUser.Role = "Technician"
	response = call(http.MethodPut, "/orders/5", `{"status":"Completed"}`, loggedIn.Token)
	if response.Code != http.StatusForbidden {
		t.Fatalf("technician close status=%d", response.Code)
	}
	response = call(http.MethodPost, "/orders", `{"title":"job","time":"09:00","scheduledDate":"2026-01-01","status":"Completed"}`, loggedIn.Token)
	if response.Code != http.StatusForbidden {
		t.Fatalf("technician completed create status=%d", response.Code)
	}
	response = call(http.MethodPut, "/orders/5", `{"status":"In progress"}`, loggedIn.Token)
	if response.Code != http.StatusOK {
		t.Fatalf("technician progress update status=%d", response.Code)
	}
	response = call(http.MethodGet, "/admin", "", loggedIn.Token)
	if response.Code != http.StatusForbidden {
		t.Fatalf("technician user management status=%d", response.Code)
	}
	state.authUser.Role = "Administrator"
	response = call(http.MethodPut, "/users/1", `{"username":"admin","fullName":"Admin","role":"Technician","isActive":true}`, loggedIn.Token)
	if response.Code != http.StatusConflict {
		t.Fatalf("last administrator demotion status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodPut, "/orders/5", `{"status":"Completed"}`, loggedIn.Token)
	if response.Code != http.StatusOK || !strings.Contains(state.workOrderUpdateQuery, "`status`") {
		t.Fatalf("administrator close status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodGet, "/auth/me", "", loggedIn.Token)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), hash) {
		t.Fatalf("current user status=%d body=%s", response.Code, response.Body.String())
	}
	state.authUser.IsActive = false
	response = call(http.MethodGet, "/auth/me", "", loggedIn.Token)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("deactivated account status=%d", response.Code)
	}
	state.authUser.IsActive = true
	state.authSession.ExpiresAt = time.Now().Add(-time.Minute)
	response = call(http.MethodGet, "/auth/me", "", loggedIn.Token)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status=%d", response.Code)
	}
	state.authSession.ExpiresAt = time.Now().Add(time.Hour)
	state.authSessionError = errors.New("db unavailable")
	response = call(http.MethodGet, "/auth/me", "", loggedIn.Token)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("database error status=%d", response.Code)
	}
	state.authSessionError = nil
	response = call(http.MethodDelete, "/auth/session", "", loggedIn.Token)
	if response.Code != http.StatusNoContent || state.authSession != nil {
		t.Fatalf("logout status=%d", response.Code)
	}
	response = call(http.MethodGet, "/auth/me", "", loggedIn.Token)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session status=%d", response.Code)
	}
	response = call(http.MethodPost, "/auth/login", `{"username":"admin","password":"correct"}`, "")
	if response.Code != http.StatusOK || state.authSession == nil || json.Unmarshal(response.Body.Bytes(), &loggedIn) != nil {
		t.Fatalf("second login status=%d", response.Code)
	}
	response = call(http.MethodPut, "/users/1/password", `{"password":"new-password"}`, loggedIn.Token)
	if response.Code != http.StatusOK || state.authSession != nil {
		t.Fatalf("password change must revoke sessions: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAuthMySQLIntegration(t *testing.T) {
	dsn := os.Getenv("CMMS_AUTH_TEST_DSN")
	if dsn == "" {
		t.Skip("CMMS_AUTH_TEST_DSN must point to an empty dedicated test database")
	}
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&User{}, &AuthSession{}, &WorkOrder{}} {
		if db.Migrator().HasTable(model) {
			t.Fatal("test database must not contain user, auth session, or work order tables")
		}
	}
	if err := db.AutoMigrate(&User{}, &AuthSession{}, &WorkOrder{}); err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	hash, ok := hashPassword(c, "correct")
	if !ok {
		t.Fatal("failed to prepare password")
	}
	admin := User{Username: "admin", FullName: "Admin", Role: "Administrator", IsActive: true, PasswordHash: &hash}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	order := WorkOrder{Title: "job", Status: "Open", ScheduledDate: "2026-01-01", Time: "09:00"}
	if err := db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	auth := &AuthHandler{DB: db}
	router.POST("/login", auth.Login)
	router.GET("/me", auth.CurrentUser)
	router.PUT("/orders/:id", (&WorkOrderHandler{DB: db}).UpdateWorkOrder)
	router.DELETE("/session", auth.Logout)
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	response := call(http.MethodPost, "/login", `{"username":"admin","password":"correct"}`, "")
	var session struct {
		Token string `json:"token"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.Model(&admin).Update("role", "Technician").Error; err != nil {
		t.Fatal(err)
	}
	response = call(http.MethodPut, "/orders/1", `{"status":"Completed"}`, session.Token)
	if response.Code != http.StatusForbidden {
		t.Fatalf("changed role close status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.Model(&admin).Update("role", "Administrator").Error; err != nil {
		t.Fatal(err)
	}
	response = call(http.MethodPut, "/orders/1", `{"status":"Completed"}`, session.Token)
	if response.Code != http.StatusOK {
		t.Fatalf("close status=%d body=%s", response.Code, response.Body.String())
	}
	var saved WorkOrder
	if err := db.First(&saved, order.ID).Error; err != nil || saved.Status != "Completed" || saved.CompletedAt == nil {
		t.Fatalf("saved work order=%+v error=%v", saved, err)
	}
	response = call(http.MethodDelete, "/session", "", session.Token)
	if response.Code != http.StatusNoContent {
		t.Fatalf("logout status=%d", response.Code)
	}
	response = call(http.MethodGet, "/me", "", session.Token)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session status=%d", response.Code)
	}
	tx := db.Begin()
	var locked User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, admin.ID).Error; err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- call(http.MethodPost, "/login", `{"username":"admin","password":"correct"}`, "")
	}()
	select {
	case response := <-result:
		tx.Rollback()
		t.Fatalf("login did not wait for password change: %d", response.Code)
	case <-time.After(150 * time.Millisecond):
	}
	newHash, ok := hashPassword(c, "new-password")
	if !ok {
		tx.Rollback()
		t.Fatal("failed to prepare new password")
	}
	if err := tx.Model(&locked).Update("password_hash", newHash).Error; err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-result:
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("old password login status=%d body=%s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login did not finish after password change")
	}
}

func TestLoginRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/login", loginRateLimit(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for i := 1; i <= 11; i++ {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/login", nil))
		want := http.StatusNoContent
		if i == 11 {
			want = http.StatusTooManyRequests
		}
		if response.Code != want {
			t.Fatalf("attempt %d: status=%d", i, response.Code)
		}
	}
}

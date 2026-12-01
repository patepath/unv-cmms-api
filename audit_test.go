package main

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestAuditAuthenticationAndAdministratorActions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger, err := newAuditLog(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.Close(); err != nil {
			t.Error(err)
		}
	})
	password := "test-password-not-for-log"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(hash)
	state := &recordTestDB{authUser: &User{ID: 1, Username: "admin", Role: "Administrator", IsActive: true, PasswordHash: &encoded}}
	conn := sql.OpenDB(recordTestConnector{state})
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(auditMiddleware(logger, db))
	auth := &AuthHandler{DB: db}
	router.POST("/api/auth/login", loginRateLimit(), auth.Login)
	router.GET("/api/auth/me", auth.CurrentUser)
	router.DELETE("/api/auth/session", auth.Logout)
	router.PUT("/api/assets/:id", func(c *gin.Context) {
		if c.Param("id") == "43" {
			c.Status(http.StatusBadRequest)
			return
		}
		c.Status(http.StatusNoContent)
	})
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		return recorder
	}
	if r := call("POST", "/api/auth/login", `{"username":"admin","password":"wrong"}`, ""); r.Code != 401 {
		t.Fatal(r.Code)
	}
	response := call("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`, "")
	var login struct {
		Token string `json:"token"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &login) != nil || login.Token == "" {
		t.Fatalf("login status %d", response.Code)
	}
	if r := call("PUT", "/api/assets/42?secret=hidden", `{"password":"body-secret"}`, login.Token); r.Code != 204 {
		t.Fatal(r.Code)
	}
	if r := call("PUT", "/api/assets/43", `{}`, login.Token); r.Code != 400 {
		t.Fatal(r.Code)
	}
	state.authUser.Role = "Technician"
	if r := call("PUT", "/api/assets/42", `{}`, login.Token); r.Code != 204 {
		t.Fatal(r.Code)
	}
	state.authUser.Role = "Administrator"
	state.authSessionError = errors.New("db unavailable")
	if r := call("PUT", "/api/assets/42", `{}`, login.Token); r.Code != 503 {
		t.Fatalf("identity lookup failure returned %d", r.Code)
	}
	state.authSessionError = nil
	if r := call("DELETE", "/api/auth/session", "", login.Token); r.Code != 204 {
		t.Fatal(r.Code)
	}
	if r := call("GET", "/api/auth/me", "", login.Token); r.Code != 401 {
		t.Fatal(r.Code)
	}
	month := time.Now().In(logger.location).Format("2006-01")
	authData, err := os.ReadFile(filepath.Join(logger.dir, "authentication-"+month+".log"))
	if err != nil {
		t.Fatal(err)
	}
	adminData, err := os.ReadFile(filepath.Join(logger.dir, "admin-audit-"+month+".log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{password, "wrong", "body-secret", login.Token, encoded, "secret=hidden"} {
		if strings.Contains(string(authData)+string(adminData), secret) {
			t.Fatalf("secret appeared in audit log: %q", secret)
		}
	}
	authEvents := parseAuditEvents(t, authData)
	if len(authEvents) != 5 || authEvents[0].Event != "authentication.login" ||
		authEvents[0].Status != 401 || authEvents[0].Username != "admin" ||
		authEvents[1].Status != 200 || authEvents[1].UserID != 1 ||
		authEvents[2].Event != "authentication.identity_lookup_error" ||
		authEvents[3].Event != "authentication.logout" || authEvents[3].UserID != 1 ||
		authEvents[4].Event != "authentication.session_check" || authEvents[4].Status != 401 {
		t.Fatalf("unexpected authentication events: %+v", authEvents)
	}
	adminEvents := parseAuditEvents(t, adminData)
	if len(adminEvents) != 2 || adminEvents[0].UserID != 1 || adminEvents[0].Username != "admin" ||
		adminEvents[0].Method != "PUT" || adminEvents[0].Path != "/api/assets/42" ||
		adminEvents[0].Route != "/api/assets/:id" || adminEvents[0].Status != 204 ||
		adminEvents[1].Status != 400 || adminEvents[1].Path != "/api/assets/43" {
		t.Fatalf("unexpected admin events: %+v", adminEvents)
	}
}

func TestAuditRateLimitedLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger, err := newAuditLog(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	router := gin.New()
	router.Use(auditMiddleware(logger, nil))
	router.POST("/api/auth/login", loginRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusUnauthorized)
	})
	for i := 0; i < 11; i++ {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/auth/login", nil))
		if i == 10 && response.Code != http.StatusTooManyRequests {
			t.Fatalf("status=%d", response.Code)
		}
	}
	data, err := os.ReadFile(filepath.Join(logger.dir, "authentication-"+time.Now().In(logger.location).Format("2006-01")+".log"))
	if err != nil {
		t.Fatal(err)
	}
	events := parseAuditEvents(t, data)
	if len(events) != 11 || events[10].Event != "authentication.login" || events[10].Status != 429 {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestAuditConcurrentWrites(t *testing.T) {
	logger, err := newAuditLog(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	const count = 20
	results := make(chan error, count)
	for i := 0; i < count; i++ {
		go func() {
			results <- logger.write("admin-audit", auditEvent{Event: "admin.mutation", Method: "PUT", Status: 200})
		}()
	}
	for i := 0; i < count; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(logger.dir, "admin-audit-"+time.Now().In(logger.location).Format("2006-01")+".log"))
	if err != nil {
		t.Fatal(err)
	}
	if events := parseAuditEvents(t, data); len(events) != count {
		t.Fatalf("got %d events, want %d", len(events), count)
	}
}

func parseAuditEvents(t *testing.T, data []byte) []auditEvent {
	t.Helper()
	var events []auditEvent
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var event auditEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func TestAuditArchiveMonthAndRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	logger, err := newAuditLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.Close(); err != nil {
			t.Error(err)
		}
	})
	files := map[string]string{
		"authentication-2026-01.log": "login\n",
		"admin-audit-2026-01.log":    "update\n",
		"unrelated.log":              "keep\n",
		"authentication-2026-02.log": "new month\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Date(2026, 1, 31, 16, 59, 59, 0, time.UTC)
	if err := logger.archiveOld(before); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "authentication-2026-01.log")); err != nil {
		t.Fatal("archived before Bangkok month ended")
	}
	if err := logger.archiveOld(before.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(dir, "cmms-2026-01.zip")
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || string(content) != files[file.Name] {
			t.Fatalf("wrong archive contents %q: %v", file.Name, err)
		}
	}
	if len(archive.File) != 2 {
		t.Fatalf("archive contains %d files", len(archive.File))
	}
	archive.Close()
	for _, name := range []string{"authentication-2026-01.log", "admin-audit-2026-01.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("original %s remains: %v", name, err)
		}
	}
	for _, name := range []string{"unrelated.log", "authentication-2026-02.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// A crash can leave source files behind after the archive was published.
	source := filepath.Join(dir, "authentication-2026-01.log")
	if err := os.WriteFile(source, []byte(files[filepath.Base(source)]), 0600); err != nil {
		t.Fatal(err)
	}
	if err := logger.archiveOld(before.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovered source still exists: %v", err)
	}
	if err := os.WriteFile(source, []byte("different content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := logger.archiveOld(before.Add(time.Second)); err == nil {
		t.Fatal("conflicting archive must fail")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("conflicting source must be preserved: %v", err)
	}
}

func TestAuditArchiveStartupAndExclusiveLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}

	source := filepath.Join(dir, "authentication-2000-01.log")
	if err := os.WriteFile(source, []byte("old event\n"), 0600); err != nil {
		t.Fatal(err)
	}
	logger, err := newAuditLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("startup did not archive old log: %v", err)
	}
	if second, err := newAuditLog(dir); err == nil {
		second.Close()
		t.Fatal("second process must not share the log directory")
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	logger, err = newAuditLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditArchiveFailureKeepsOriginal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "authentication-2000-01.log")
	if err := os.WriteFile(source, []byte("event\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmms-2000-01.zip"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	logger, err := newAuditLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	if err := logger.archiveOld(time.Now()); err == nil {
		t.Fatal("corrupt archive must not be accepted")
	}
	content, err := os.ReadFile(source)
	if err != nil || string(content) != "event\n" {
		t.Fatalf("original not preserved: %v", err)
	}
}

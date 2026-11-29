package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestWorkOrderMySQLIntegration(t *testing.T) {
	dsn := os.Getenv("CMMS_WORKORDER_TEST_DSN")
	if dsn == "" {
		t.Skip("CMMS_WORKORDER_TEST_DSN must point to an empty dedicated test database")
	}
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasTable("work_orders") || db.Migrator().HasTable("work_order_attachments") ||
		db.Migrator().HasTable("assets") || db.Migrator().HasTable("data_migrations") ||
		db.Migrator().HasTable("users") || db.Migrator().HasTable("auth_sessions") {
		t.Fatal("test database must not contain work order, asset, or migration tables")
	}
	if err := db.Exec(`CREATE TABLE assets (
		id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, equipment_code VARCHAR(50), deleted_at DATETIME(3)
	) ENGINE=InnoDB`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO assets (equipment_code) VALUES ('A1'), ('DUP'), ('DUP')`).Error; err != nil {
		t.Fatal(err)
	}
	err = db.Exec(`CREATE TABLE work_orders (
		id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, title VARCHAR(255) NOT NULL,
		asset VARCHAR(255) NOT NULL, priority VARCHAR(20) NOT NULL DEFAULT 'Medium',
		assignee VARCHAR(255) NOT NULL DEFAULT 'Unassigned',
		status VARCHAR(30) NOT NULL DEFAULT 'Open', scheduled_date DATE NOT NULL,
		time VARCHAR(5) NOT NULL, created_at DATETIME(3), updated_at DATETIME(3)
	) ENGINE=InnoDB`).Error
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO work_orders (title, asset, scheduled_date, time)
		VALUES ('existing', 'A1', '2026-01-01', '09:00')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&WorkOrder{}, &WorkOrderAttachment{}, &DataMigration{}, &User{}, &AuthSession{}); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorkOrderAssets(db); err != nil {
		t.Fatal(err)
	}
	var old WorkOrder
	if err := db.First(&old, 1).Error; err != nil || old.Details != "" || old.WorkLog != "" || old.Status != "Open" ||
		old.AssetID == nil || *old.AssetID != 1 || old.LegacyAsset == nil || *old.LegacyAsset != "A1" {
		t.Fatalf("existing order: %+v, error: %v", old, err)
	}

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(oldDir); err != nil {
			t.Error(err)
		}
	}()

	orders := &WorkOrderHandler{DB: db}
	admin := User{Username: "test-admin", FullName: "Test", Role: "Administrator", IsActive: true}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("x", 43)
	if err := db.Create(&AuthSession{TokenHash: tokenHash(token), UserID: admin.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	attachments := &WorkOrderAttachmentHandler{DB: db}
	router := gin.New()
	router.GET("/orders", orders.GetWorkOrders)
	router.GET("/orders/:id", orders.GetWorkOrder)
	router.POST("/orders", orders.CreateWorkOrder)
	router.PUT("/orders/:id", orders.UpdateWorkOrder)
	router.GET("/attachments/:workOrderId", attachments.GetAttachments)
	router.POST("/attachments/:workOrderId/multiple", attachments.UploadAttachments)
	router.DELETE("/attachments/:id", attachments.DeleteAttachment)
	router.GET("/download/:id", attachments.DownloadAttachment)
	call := func(method, path, body, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}

	response := call(http.MethodGet, "/orders", "", "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"asset":`) || !strings.Contains(response.Body.String(), `"assetId":1`) {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodGet, "/orders/1", "", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"assetId":1`) {
		t.Fatalf("get status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodGet, "/orders/999", "", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodPost, "/orders", `{"title":"new","assetId":1,"details":"inspect belt","priority":"High","assignee":"Unassigned","status":"Open","scheduledDate":"2026-01-01","time":"10:00"}`, "application/json")
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	var created WorkOrder
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Details != "inspect belt" || created.AssetID == nil || *created.AssetID != 1 {
		t.Fatalf("created order: %+v error=%v", created, err)
	}
	response = call(http.MethodPost, "/orders", `{"title":"invalid","assetId":999,"scheduledDate":"2026-01-01","time":"10:00"}`, "application/json")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid asset status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodPost, "/orders", `{"title":"unlinked","scheduledDate":"2026-01-01","time":"10:00"}`, "application/json")
	if response.Code != http.StatusCreated {
		t.Fatalf("unlinked create status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.Exec(`INSERT INTO work_orders (title, asset, scheduled_date, time)
		VALUES ('ambiguous', 'DUP', '2026-01-01', '09:00'),
		       ('unmatched', 'later', '2026-01-01', '09:00'),
		       ('case mismatch', 'a1', '2026-01-01', '09:00')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", "work_order_asset_id").Delete(&DataMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateWorkOrderAssets(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO assets (equipment_code) VALUES ('later')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateWorkOrderAssets(db); err != nil {
		t.Fatal(err)
	}
	var unresolved []WorkOrder
	if err := db.Where("title IN ?", []string{"ambiguous", "unmatched", "case mismatch"}).Find(&unresolved).Error; err != nil || len(unresolved) != 3 {
		t.Fatalf("unresolved orders: %+v error=%v", unresolved, err)
	}
	for _, order := range unresolved {
		if order.AssetID != nil || order.LegacyAsset == nil {
			t.Fatalf("unexpected migration of unresolved order: %+v", order)
		}
	}
	response = call(http.MethodPut, "/orders/2", `{"workLog":"first result"}`, "application/json")
	if response.Code != http.StatusOK {
		t.Fatalf("save work log status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&created, 2).Error; err != nil || created.Details != "inspect belt" || created.WorkLog != "first result" {
		t.Fatalf("saved order: %+v error=%v", created, err)
	}
	response = call(http.MethodPut, "/orders/2", `{"workLog":"revised result","details":""}`, "application/json")
	if response.Code != http.StatusOK {
		t.Fatalf("update details and work log status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&created, 2).Error; err != nil || created.Details != "" || created.WorkLog != "revised result" {
		t.Fatalf("updated order: %+v error=%v", created, err)
	}
	response = call(http.MethodPut, "/orders/2", `{"assetId":2}`, "application/json")
	if response.Code != http.StatusOK {
		t.Fatalf("change asset status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&created, 2).Error; err != nil || created.AssetID == nil || *created.AssetID != 2 {
		t.Fatalf("changed asset order: %+v error=%v", created, err)
	}
	response = call(http.MethodPut, "/orders/2", `{"assetId":999}`, "application/json")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid asset update status=%d body=%s", response.Code, response.Body.String())
	}
	response = call(http.MethodPut, "/orders/2", `{"assetId":null}`, "application/json")
	if response.Code != http.StatusOK {
		t.Fatalf("clear asset status=%d body=%s", response.Code, response.Body.String())
	}
	if err := db.First(&created, 2).Error; err != nil || created.AssetID != nil {
		t.Fatalf("cleared asset order: %+v error=%v", created, err)
	}

	// A save must wait for another transaction holding the same job lock.
	tx := db.Begin()
	var locked WorkOrder
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, 1).Error; err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- call(http.MethodPut, "/orders/1", `{"workLog":"original"}`, "application/json")
	}()
	select {
	case response := <-result:
		tx.Rollback()
		t.Fatalf("save did not wait for row lock: %s", response.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-result:
		if response.Code != http.StatusOK {
			t.Fatalf("save status=%d body=%s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("save did not finish after lock release")
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, contents := range []string{"first", "second"} {
		part, err := writer.CreateFormFile("files", "photo.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/attachments/1/multiple", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload status=%d body=%s", response.Code, response.Body.String())
	}
	var uploaded struct {
		Uploaded []WorkOrderAttachment `json:"uploaded"`
		Failed   []string              `json:"failed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if len(uploaded.Uploaded) != 2 || len(uploaded.Failed) != 0 || uploaded.Uploaded[0].FilePath == uploaded.Uploaded[1].FilePath {
		t.Fatalf("unexpected attachments: %+v", uploaded)
	}
	for i, attachment := range uploaded.Uploaded {
		if filepath.Dir(attachment.FilePath) != uploadDirectory(time.Now()) {
			t.Errorf("unexpected upload directory %q", attachment.FilePath)
		}
		content, err := os.ReadFile(attachment.FilePath)
		if err != nil || string(content) != []string{"first", "second"}[i] {
			t.Fatalf("content=%q error=%v", content, err)
		}
	}
	response = call(http.MethodDelete, "/attachments/2", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("delete open attachment status=%d body=%s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(uploaded.Uploaded[1].FilePath); !os.IsNotExist(err) {
		t.Fatalf("deleted attachment remains on disk: %v", err)
	}

	response = call(http.MethodPut, "/orders/1", `{"workLog":"new result","status":"Completed"}`, "application/json")
	if response.Code != http.StatusOK {
		t.Fatalf("close status=%d body=%s", response.Code, response.Body.String())
	}
	var closed WorkOrder
	if err := json.Unmarshal(response.Body.Bytes(), &closed); err != nil {
		t.Fatal(err)
	}
	if closed.Status != "Completed" || closed.WorkLog != "new result" || closed.CompletedAt == nil || closed.Title != "existing" {
		t.Fatalf("closed order: %+v", closed)
	}
	for _, test := range []struct {
		method, path, body string
	}{
		{http.MethodPut, "/orders/1", `{"workLog":"changed","status":"Open"}`},
		{http.MethodPost, "/attachments/1/multiple", ""},
		{http.MethodDelete, "/attachments/1", ""},
	} {
		response = call(test.method, test.path, test.body, "application/json")
		if response.Code != http.StatusConflict {
			t.Errorf("%s %s status=%d body=%s", test.method, test.path, response.Code, response.Body.String())
		}
	}
	response = call(http.MethodGet, "/download/1", "", "")
	if response.Code != http.StatusOK || response.Body.String() != "first" {
		t.Fatalf("download status=%d body=%q", response.Code, response.Body.String())
	}
	if err := db.First(&closed, 1).Error; err != nil || closed.WorkLog != "new result" || closed.Status != "Completed" {
		t.Fatalf("saved order: %+v error=%v", closed, err)
	}
}

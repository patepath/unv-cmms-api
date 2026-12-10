package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestWorkflowRoundTripsMySQL(t *testing.T) {
	dsn := os.Getenv("CMMS_WORKFLOW_ROUNDTRIP_TEST_DSN")
	if dsn == "" {
		t.Skip("set CMMS_WORKFLOW_ROUNDTRIP_TEST_DSN to an isolated cmms_workflow_roundtrip_test database")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.DBName != "cmms_workflow_roundtrip_test" {
		t.Fatal("integration test requires the dedicated cmms_workflow_roundtrip_test database")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&Category{}, &Brand{}, &Building{}, &SpecTransformer{}, &SpecGenerator{},
		&SpecElectricalPanel{}, &SpecFireAlarm{}, &SpecPump{}, &SpecPaddleWheel{}, &Asset{},
		&WorkOrder{}, &WorkOrderAttachment{}, &ServiceRecord{}, &Attachment{}, &User{}, &AuthSession{}); err != nil {
		t.Fatal(err)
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

	runID := time.Now().UnixNano()
	admin := User{Username: fmt.Sprintf("workflow-test-%d", runID), FullName: "Test", Role: "Administrator", IsActive: true}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		t.Fatal(err)
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	if err := db.Create(&AuthSession{TokenHash: tokenHash(token), UserID: admin.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	assets := make([]Asset, 15)
	for i := range assets {
		assets[i].EquipmentCode = fmt.Sprintf("WORKFLOW-%d-%02d", runID, i+1)
	}
	if err := db.Create(&assets).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	workOrders := &WorkOrderHandler{DB: db}
	records := &ServiceRecordHandler{DB: db}
	workAttachments := &WorkOrderAttachmentHandler{DB: db}
	attachments := &AttachmentHandler{DB: db}
	router.POST("/workOrder", workOrders.CreateWorkOrder)
	router.PUT("/workOrder/:id", workOrders.UpdateWorkOrder)
	router.GET("/workOrder/:id", workOrders.GetWorkOrder)
	router.POST("/workOrderAttachment/:workOrderId/multiple", workAttachments.UploadAttachments)
	router.GET("/workOrderAttachment/:workOrderId", workAttachments.GetAttachments)
	router.GET("/workOrderAttachment/download/:id", workAttachments.DownloadAttachment)
	router.POST("/serviceRecord", records.CreateServiceRecord)
	router.PUT("/serviceRecord/:id", records.UpdateServiceRecord)
	router.GET("/serviceRecord/:id", records.GetServiceRecord)
	router.POST("/attachment/:serviceRecordId", attachments.UploadAttachment)
	router.POST("/attachment/:serviceRecordId/multiple", attachments.UploadAttachments)
	router.GET("/attachment/:serviceRecordId", attachments.GetAttachments)
	router.GET("/attachment/download/:id", attachments.DownloadAttachment)

	call := func(t *testing.T, method, path string, body []byte, contentType string, authenticated bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if authenticated {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: got status %d, want %d; body=%s", method, path, response.Code, status, response.Body.String())
		}
		return response
	}
	jsonCall := func(t *testing.T, method, path string, input any, authenticated bool, status int, output any) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		response := call(t, method, path, body, "application/json", authenticated, status)
		if output != nil {
			if err := json.Unmarshal(response.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
	}
	upload := func(t *testing.T, route, field, filename, content string, single bool) uint {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile(field, filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		response := call(t, http.MethodPost, route, body.Bytes(), form.FormDataContentType(), true, http.StatusCreated)
		var uploaded struct {
			Uploaded []struct {
				ID uint `json:"id"`
			} `json:"uploaded"`
			Failed []string `json:"failed"`
		}
		if single {
			var attachment struct {
				ID uint `json:"id"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &attachment); err != nil || attachment.ID == 0 {
				t.Fatalf("invalid single upload response: %s (%v)", response.Body.String(), err)
			}
			return attachment.ID
		}
		if err := json.Unmarshal(response.Body.Bytes(), &uploaded); err != nil || len(uploaded.Uploaded) != 1 || len(uploaded.Failed) != 0 || uploaded.Uploaded[0].ID == 0 {
			t.Fatalf("invalid multi-upload response: %s (%v)", response.Body.String(), err)
		}
		return uploaded.Uploaded[0].ID
	}
	checkAttachment := func(t *testing.T, listPath, downloadPath string, id uint, filename, content string) {
		t.Helper()
		var list []struct {
			ID       uint   `json:"id"`
			FileName string `json:"fileName"`
			FileSize int64  `json:"fileSize"`
		}
		jsonCall(t, http.MethodGet, listPath, nil, true, http.StatusOK, &list)
		if len(list) != 1 || list[0].ID != id || list[0].FileName != filename || list[0].FileSize != int64(len(content)) {
			t.Fatalf("incorrect attachment list: %+v", list)
		}
		response := call(t, http.MethodGet, fmt.Sprintf(downloadPath, id), nil, "", true, http.StatusOK)
		if response.Body.String() != content {
			t.Fatalf("downloaded file content differs: %q", response.Body.String())
		}
	}

	for _, kind := range []string{"workOrder", "OM", "PM"} {
		t.Run(kind, func(t *testing.T) {
			for i := 1; i <= 50; i++ {
				t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
					assetID := assets[(i-1)%len(assets)].ID
					label := fmt.Sprintf("TEST-%s-%02d", kind, i)
					filename := label + ".txt"
					content := "Attachment for " + label
					details := label + " edited"
					workLog := label + " work log"
					if kind == "workOrder" {
						input := map[string]any{"assetId": assetID, "title": label, "details": label, "status": "Open",
							"priority": []string{"Low", "Medium", "High"}[(i-1)%3], "assignee": "Unassigned",
							"scheduledDate": "2026-12-10", "time": fmt.Sprintf("%02d:%02d", i%24, i%60)}
						var order WorkOrder
						jsonCall(t, http.MethodPost, "/workOrder", input, true, http.StatusCreated, &order)
						if order.ID == 0 || order.Status != "Open" || order.AssetID == nil || *order.AssetID != assetID {
							t.Fatalf("incorrect created work order: %+v", order)
						}
						orderPath := fmt.Sprintf("/workOrder/%d", order.ID)
						listPath := fmt.Sprintf("/workOrderAttachment/%d", order.ID)
						jsonCall(t, http.MethodPut, orderPath, map[string]any{"details": details, "workLog": workLog}, true, http.StatusOK, nil)
						attachmentID := upload(t, listPath+"/multiple", "files", filename, content, false)
						checkAttachment(t, listPath, "/workOrderAttachment/download/%d", attachmentID, filename, content)
						jsonCall(t, http.MethodPut, orderPath, map[string]any{"status": "Completed"}, false, http.StatusUnauthorized, nil)
						jsonCall(t, http.MethodPut, orderPath, map[string]any{"status": "Completed"}, true, http.StatusOK, nil)
						order = WorkOrder{}
						jsonCall(t, http.MethodGet, orderPath, nil, true, http.StatusOK, &order)
						if order.Status != "Completed" || order.CompletedAt == nil || order.Title != label ||
							order.Details != details || order.WorkLog != workLog || order.AssetID == nil || *order.AssetID != assetID {
							t.Fatalf("incorrect completed work order: %+v", order)
						}
						checkAttachment(t, listPath, "/workOrderAttachment/download/%d", attachmentID, filename, content)
						jsonCall(t, http.MethodPut, orderPath, map[string]any{"workLog": "not allowed"}, true, http.StatusConflict, nil)
						call(t, http.MethodPost, listPath+"/multiple", nil, "", true, http.StatusConflict)
						return
					}

					input := map[string]any{"assetId": assetID, "recordType": kind, "serviceDate": "2026-12-10T09:00:00Z", "details": label}
					checklistCode := ""
					if kind == "PM" {
						codes := []string{"05", "06", "07", "09", "10", "11", "12", "13", "14", "15", "16", "17", "18"}
						checklistCode = "FO-BGM-MAN-" + codes[(i-1)%len(codes)]
						input["pmChecklist"] = PMChecklist{FormCode: checklistCode, FormName: "Test checklist",
							Items: []PMChecklistItem{{ID: "1", Title: label, Status: "normal", MeasuredValue: fmt.Sprint(i)}}}
					}
					var record ServiceRecord
					jsonCall(t, http.MethodPost, "/serviceRecord", input, true, http.StatusCreated, &record)
					if record.ID == 0 || record.RecordType != kind || record.AssetID != uint(assetID) || record.IsCompleted {
						t.Fatalf("incorrect created service record: %+v", record)
					}
					recordPath := fmt.Sprintf("/serviceRecord/%d", record.ID)
					listPath := fmt.Sprintf("/attachment/%d", record.ID)
					jsonCall(t, http.MethodPut, recordPath, map[string]any{"details": details, "workLog": workLog}, true, http.StatusOK, nil)
					single := i%2 == 0
					route, field := listPath+"/multiple", "files"
					if single {
						route, field = listPath, "file"
					}
					attachmentID := upload(t, route, field, filename, content, single)
					checkAttachment(t, listPath, "/attachment/download/%d", attachmentID, filename, content)
					jsonCall(t, http.MethodPut, recordPath, map[string]any{"isCompleted": true}, false, http.StatusUnauthorized, nil)
					jsonCall(t, http.MethodPut, recordPath, map[string]any{"isCompleted": true}, true, http.StatusOK, nil)
					record = ServiceRecord{}
					jsonCall(t, http.MethodGet, recordPath, nil, true, http.StatusOK, &record)
					if !record.IsCompleted || record.CompletedAt == nil || record.RecordType != kind ||
						record.AssetID != uint(assetID) || record.Details != details || record.WorkLog != workLog {
						t.Fatalf("incorrect completed service record: %+v", record)
					}
					if kind == "PM" && (record.PMChecklist == nil || record.PMChecklist.FormCode != checklistCode || len(record.PMChecklist.Items) != 1 ||
						record.PMChecklist.Items[0].Title != label || record.PMChecklist.Items[0].MeasuredValue != fmt.Sprint(i)) {
						t.Fatalf("incorrect PM checklist: %+v", record.PMChecklist)
					}
					checkAttachment(t, listPath, "/attachment/download/%d", attachmentID, filename, content)
					jsonCall(t, http.MethodPut, recordPath, map[string]any{"workLog": "not allowed"}, true, http.StatusConflict, nil)
					call(t, http.MethodPost, route, nil, "", true, http.StatusConflict)
				})
			}
		})
	}
	files, err := filepath.Glob(filepath.Join("uploads", "*", "*"))
	if err != nil || len(files) != 150 {
		t.Fatalf("expected 150 uploaded files, got %d: %v", len(files), err)
	}
}

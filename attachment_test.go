package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestUploadDirectoryUsesUploadYear(t *testing.T) {
	for _, year := range []int{2025, 2026} {
		date := time.Date(year, time.December, 31, 23, 59, 59, 0, time.Local)
		if got, want := uploadDirectory(date), filepath.Join("uploads", strconv.Itoa(year)); got != want {
			t.Errorf("uploadDirectory(%v) = %q, want %q", date, got, want)
		}
	}
}

func TestAttachmentUploadsUseYearDirectories(t *testing.T) {
	gin.SetMode(gin.TestMode)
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

	for _, tt := range []struct {
		name  string
		path  string
		field string
		files []string
	}{
		{"single", "/attachment/5", "file", []string{"single.txt"}},
		{"multiple", "/attachment/5/multiple", "files", []string{"first.txt", "second.txt"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state := &recordTestDB{recordType: "PM"}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			handler := &AttachmentHandler{DB: db}
			router := gin.New()
			router.POST("/attachment/:serviceRecordId", handler.UploadAttachment)
			router.POST("/attachment/:serviceRecordId/multiple", handler.UploadAttachments)

			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for _, name := range tt.files {
				part, err := writer.CreateFormFile(tt.field, name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write([]byte(name)); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, tt.path, &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			before := time.Now()
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			after := time.Now()
			if response.Code != http.StatusCreated {
				t.Fatalf("status=%d response=%s", response.Code, response.Body.String())
			}

			var attachments []Attachment
			if tt.field == "file" {
				var attachment Attachment
				if err := json.Unmarshal(response.Body.Bytes(), &attachment); err != nil {
					t.Fatal(err)
				}
				attachments = append(attachments, attachment)
			} else {
				var result struct {
					Uploaded []Attachment `json:"uploaded"`
					Failed   []string     `json:"failed"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if len(result.Failed) != 0 {
					t.Fatalf("upload failures: %v", result.Failed)
				}
				attachments = result.Uploaded
			}
			if len(attachments) != len(tt.files) || state.writes != len(tt.files) || state.commits != 1 {
				t.Fatalf("attachments=%d writes=%d commits=%d", len(attachments), state.writes, state.commits)
			}
			for i, attachment := range attachments {
				dir := filepath.Dir(attachment.FilePath)
				if dir != uploadDirectory(before) && dir != uploadDirectory(after) {
					t.Errorf("unexpected upload directory %q", dir)
				}
				content, err := os.ReadFile(attachment.FilePath)
				if err != nil || string(content) != tt.files[i] {
					t.Errorf("saved file content=%q error=%v", content, err)
				}
				found := false
				for _, arg := range state.insertArgs {
					if arg.Value == attachment.FilePath {
						found = true
					}
				}
				if !found {
					t.Errorf("path %q was not included in the database insert", attachment.FilePath)
				}
			}
		})
	}
}

func TestDownloadAttachmentFromExistingPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	filePath := filepath.Join(t.TempDir(), "existing.txt")
	if err := os.WriteFile(filePath, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	state := &recordTestDB{filePath: filePath}
	conn := sql.OpenDB(recordTestConnector{state})
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/attachment/:id", (&AttachmentHandler{DB: db}).DownloadAttachment)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/attachment/7", nil))
	if response.Code != http.StatusOK || response.Body.String() != "existing" {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}
}

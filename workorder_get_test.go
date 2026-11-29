package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestGetWorkOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		state      recordTestDB
		wantStatus int
		wantBody   string
	}{
		{"found", recordTestDB{}, http.StatusOK, `"title":"repair"`},
		{"missing", recordTestDB{workOrderMissing: true}, http.StatusNotFound, "Work order not found"},
		{"database error", recordTestDB{workOrderError: errors.New("database failure")}, http.StatusInternalServerError, "database failure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := sql.OpenDB(recordTestConnector{&tt.state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			router.GET("/workOrder/:id", (&WorkOrderHandler{DB: db}).GetWorkOrder)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/workOrder/5", nil))
			if response.Code != tt.wantStatus || !strings.Contains(response.Body.String(), tt.wantBody) {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if len(tt.state.workOrderArgs) == 0 || tt.state.workOrderArgs[0].Value != "5" {
				t.Fatalf("unexpected query arguments: %+v", tt.state.workOrderArgs)
			}
		})
	}
}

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

func TestUpdateWorkOrderAsset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name          string
		body          string
		state         recordTestDB
		wantStatus    int
		assetUpdate   bool
		assetValue    any
		wantAssetJSON string
	}{
		{"omitted preserves asset", `{"details":"changed"}`, recordTestDB{}, http.StatusOK, false, nil, `"assetId":1`},
		{"select asset", `{"assetId":5}`, recordTestDB{}, http.StatusOK, true, int64(5), `"assetId":5`},
		{"clear asset", `{"assetId":null}`, recordTestDB{}, http.StatusOK, true, nil, `"assetId":null`},
		{"missing asset", `{"assetId":999}`, recordTestDB{assetMissing: true}, http.StatusBadRequest, false, nil, ""},
		{"invalid asset", `{"assetId":"5"}`, recordTestDB{}, http.StatusBadRequest, false, nil, ""},
		{"zero asset", `{"assetId":0}`, recordTestDB{}, http.StatusBadRequest, false, nil, ""},
		{"database error", `{"assetId":5}`, recordTestDB{assetError: errors.New("database failure")}, http.StatusInternalServerError, false, nil, ""},
		{"completed order", `{"assetId":null}`, recordTestDB{workOrderStatus: "Completed"}, http.StatusConflict, false, nil, ""},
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
			router.PUT("/orders/:id", (&WorkOrderHandler{DB: db}).UpdateWorkOrder)
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPut, "/orders/5", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tt.wantStatus != http.StatusOK {
				if tt.state.writes != 0 || tt.state.commits != 0 {
					t.Fatalf("unexpected write: %+v", tt.state)
				}
				return
			}
			if !strings.Contains(response.Body.String(), tt.wantAssetJSON) {
				t.Fatalf("unexpected asset in response: %s", response.Body.String())
			}
			hasAssetUpdate := strings.Contains(tt.state.workOrderUpdateQuery, "`asset_id`")
			if hasAssetUpdate != tt.assetUpdate {
				t.Fatalf("query=%s", tt.state.workOrderUpdateQuery)
			}
			if tt.assetUpdate && (len(tt.state.workOrderUpdateArgs) == 0 || tt.state.workOrderUpdateArgs[0].Value != tt.assetValue) {
				t.Fatalf("update args=%+v", tt.state.workOrderUpdateArgs)
			}
		})
	}
}

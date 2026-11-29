package main

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestAssetGPS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		method     string
		body       string
		wantStatus int
		wantLat    *float64
		wantLon    *float64
	}{
		{"create coordinates", "POST", `{"latitude":13.123456,"longitude":100.654321}`, 201, floatPtr(13.123456), floatPtr(100.654321)},
		{"update coordinates", "PUT", `{"latitude":0,"longitude":0}`, 200, floatPtr(0), floatPtr(0)},
		{"preserve omitted coordinates", "PUT", `{"location":"new"}`, 200, floatPtr(12), floatPtr(99)},
		{"clear coordinates", "PUT", `{"latitude":null,"longitude":null}`, 200, nil, nil},
		{"reject incomplete create", "POST", `{"latitude":13}`, 400, nil, nil},
		{"reject partial clear", "PUT", `{"latitude":null}`, 400, nil, nil},
		{"reject invalid latitude", "PUT", `{"latitude":91,"longitude":100}`, 400, nil, nil},
		{"reject invalid longitude", "PUT", `{"latitude":13,"longitude":-181}`, 400, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &recordTestDB{assetLatitude: float64(12), assetLongitude: float64(99)}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			handler := &AssetHandler{DB: db}
			router := gin.New()
			router.POST("/asset", handler.CreateAsset)
			router.PUT("/asset/:asset_id", handler.UpdateAsset)
			path := "/asset"
			if tt.method == "PUT" {
				path += "/5"
			}
			request := httptest.NewRequest(tt.method, path, strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tt.wantStatus == 400 {
				if state.writes != 0 || state.commits != 0 {
					t.Fatalf("invalid coordinates were written: %+v", state)
				}
				return
			}
			var asset Asset
			if err := json.Unmarshal(response.Body.Bytes(), &asset); err != nil {
				t.Fatal(err)
			}
			if !sameFloat(asset.Latitude, tt.wantLat) || !sameFloat(asset.Longitude, tt.wantLon) {
				t.Fatalf("unexpected coordinates: %v, %v", asset.Latitude, asset.Longitude)
			}
			args := state.assetUpdateArgs
			if tt.method == "POST" {
				args = state.assetInsertArgs
			}
			if len(args) == 0 || state.commits != 1 {
				t.Fatalf("asset was not written and committed: %+v", state)
			}
			if tt.method == "PUT" {
				for column, expected := range map[string]*float64{"latitude": tt.wantLat, "longitude": tt.wantLon} {
					index := strings.Index(state.assetUpdateQuery, "`"+column+"`=?")
					if index < 0 {
						t.Fatalf("missing %s in update: %s", column, state.assetUpdateQuery)
					}
					argIndex := strings.Count(state.assetUpdateQuery[:index], "?")
					if argIndex >= len(args) {
						t.Fatalf("missing argument for %s", column)
					}
					actual := args[argIndex].Value
					if (expected == nil && actual != nil) || (expected != nil && actual != *expected) {
						t.Fatalf("%s database argument = %v, want %v", column, actual, expected)
					}
				}
			}
			for _, value := range []*float64{tt.wantLat, tt.wantLon} {
				if value == nil {
					continue
				}
				found := false
				for _, arg := range args {
					found = found || arg.Value == *value
				}
				if !found {
					t.Fatalf("coordinate %v missing from database write: %+v", *value, args)
				}
			}
		})
	}
}

func floatPtr(value float64) *float64 { return &value }

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestWorkGPSPersistence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name      string
		body      string
		assetLat  any
		assetLon  any
		assetErr  error
		completed bool
		status    int
		latitude  *float64
		longitude *float64
		distance  *float64
	}{
		{"calculated distance", `{"workLog":"done","latitude":0,"longitude":0.001}`, float64(0), float64(0), nil, false, 200, gpsNumber(0), gpsNumber(0.001), gpsNumber(111.1949266)},
		{"missing asset position", `{"workLog":"done","latitude":0,"longitude":0.001}`, nil, nil, nil, false, 200, gpsNumber(0), gpsNumber(0.001), nil},
		{"missing GPS preserves prior values", `{"workLog":"done"}`, float64(0), float64(0), nil, false, 200, gpsNumber(1), gpsNumber(2), gpsNumber(3)},
		{"clear GPS", `{"latitude":null,"longitude":null}`, float64(0), float64(0), nil, false, 200, nil, nil, nil},
		{"incomplete GPS", `{"latitude":0}`, float64(0), float64(0), nil, false, 400, nil, nil, nil},
		{"partially null GPS", `{"latitude":null,"longitude":0}`, float64(0), float64(0), nil, false, 400, nil, nil, nil},
		{"invalid GPS", `{"latitude":91,"longitude":0}`, float64(0), float64(0), nil, false, 400, nil, nil, nil},
		{"client distance rejected", `{"distanceMeters":0}`, float64(0), float64(0), nil, false, 400, nil, nil, nil},
		{"asset lookup error", `{"latitude":0,"longitude":0}`, nil, nil, errors.New("db error"), false, 500, nil, nil, nil},
		{"closed job", `{"workLog":"done","latitude":0,"longitude":0}`, float64(0), float64(0), nil, true, 409, nil, nil, nil},
	}
	for _, kind := range []string{"OM", "PM", "WorkOrder"} {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				state := &recordTestDB{
					recordType: kind, completed: tt.completed, assetLatitude: tt.assetLat,
					assetLongitude: tt.assetLon, assetError: tt.assetErr,
					recordLatitude: float64(1), recordLongitude: float64(2), recordDistance: float64(3),
					workOrderLatitude: float64(1), workOrderLongitude: float64(2), workOrderDistance: float64(3),
				}
				if tt.completed {
					state.workOrderStatus = "Completed"
				}
				conn := sql.OpenDB(recordTestConnector{state})
				defer conn.Close()
				db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
				if err != nil {
					t.Fatal(err)
				}
				router := gin.New()
				if kind == "WorkOrder" {
					router.PUT("/jobs/:id", (&WorkOrderHandler{DB: db}).UpdateWorkOrder)
				} else {
					router.PUT("/jobs/:id", (&ServiceRecordHandler{DB: db}).UpdateServiceRecord)
				}
				request := httptest.NewRequest(http.MethodPut, "/jobs/5", strings.NewReader(tt.body))
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				if response.Code != tt.status {
					t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
				}
				if tt.status != 200 {
					if state.writes != 0 || state.commits != 0 {
						t.Fatalf("unexpected write or commit")
					}
					return
				}
				var result struct {
					Latitude  *float64 `json:"latitude"`
					Longitude *float64 `json:"longitude"`
					Distance  *float64 `json:"distanceMeters"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				for _, item := range []struct {
					name      string
					got, want *float64
				}{{"latitude", result.Latitude, tt.latitude}, {"longitude", result.Longitude, tt.longitude}, {"distance", result.Distance, tt.distance}} {
					if (item.got == nil) != (item.want == nil) ||
						item.got != nil && math.Abs(*item.got-*item.want) > 0.001 {
						t.Fatalf("%s got %v want %v; response=%s", item.name, item.got, item.want, response.Body.String())
					}
				}
				if state.writes != 1 || state.commits != 1 {
					t.Fatalf("writes=%d commits=%d", state.writes, state.commits)
				}
				if tt.name == "calculated distance" {
					args := state.updateArgs
					if kind == "WorkOrder" {
						args = state.workOrderUpdateArgs
					}
					found := false
					for _, arg := range args {
						if value, ok := arg.Value.(float64); ok && math.Abs(value-111.1949266) < 0.001 {
							found = true
						}
					}
					if !found {
						t.Fatalf("distance missing from database write: %+v", args)
					}
				}
			})
		}
	}
}

func gpsNumber(value float64) *float64 { return &value }

func TestWorkGPSDistanceClearedWhenAssetChanges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, kind := range []string{"OM", "PM", "WorkOrder"} {
		t.Run(kind, func(t *testing.T) {
			state := &recordTestDB{
				recordType: kind, recordLatitude: float64(1), recordLongitude: float64(2), recordDistance: float64(3),
				workOrderLatitude: float64(1), workOrderLongitude: float64(2), workOrderDistance: float64(3),
			}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			if kind == "WorkOrder" {
				router.PUT("/jobs/:id", (&WorkOrderHandler{DB: db}).UpdateWorkOrder)
			} else {
				router.PUT("/jobs/:id", (&ServiceRecordHandler{DB: db}).UpdateServiceRecord)
			}
			request := httptest.NewRequest(http.MethodPut, "/jobs/5", strings.NewReader(`{"assetId":5}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != 200 || !strings.Contains(response.Body.String(), `"distanceMeters":null`) ||
				!strings.Contains(response.Body.String(), `"latitude":1`) {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if kind == "WorkOrder" && !strings.Contains(state.workOrderUpdateQuery, "`distance_meters`=?") {
				t.Fatalf("distance not cleared: %s", state.workOrderUpdateQuery)
			}
		})
	}
}

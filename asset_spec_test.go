package main

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func updateAssetWithState(t *testing.T, state *recordTestDB, body string) *httptest.ResponseRecorder {
	t.Helper()
	conn := sql.OpenDB(recordTestConnector{state})
	t.Cleanup(func() { conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.PUT("/asset/:asset_id", (&AssetHandler{DB: db}).UpdateAsset)
	request := httptest.NewRequest("PUT", "/asset/5", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func countSpecStatements(state *recordTestDB, prefix string) int {
	count := 0
	for _, statement := range state.specStatements {
		if strings.HasPrefix(statement, prefix) {
			count++
		}
	}
	return count
}

func TestUpdateAssetDeletesPreviousSpecOnCategoryChange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(1), assetSpecTransformer: int64(9)}

	response := updateAssetWithState(t, state,
		`{"category_id":3,"spec_generator":{"engine_model":"GX-100"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_generators`") != 1 {
		t.Fatalf("expected spec generator insert, statements: %v", state.specStatements)
	}
	if countSpecStatements(state, "DELETE FROM `spec_transformers`") != 1 {
		t.Fatalf("expected old spec transformer delete, statements: %v", state.specStatements)
	}
	if len(state.specDeleteArgs) != 1 || state.specDeleteArgs[0].Value != int64(9) {
		t.Fatalf("expected delete of spec transformer 9, args: %+v", state.specDeleteArgs)
	}
}

func TestUpdateAssetKeepsSpecWhenCategoryUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(1), assetSpecTransformer: int64(9)}

	response := updateAssetWithState(t, state,
		`{"category_id":1,"spec_transformer":{"id":9,"transformer_type":"Dry Type"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "UPDATE `spec_transformers`") != 1 {
		t.Fatalf("expected spec transformer update, statements: %v", state.specStatements)
	}
	if countSpecStatements(state, "DELETE FROM `spec_") != 0 {
		t.Fatalf("no spec should be deleted, statements: %v", state.specStatements)
	}
}

func TestUpdateAssetPreservesSpecWhenPayloadOmitsIt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(1), assetSpecTransformer: int64(9)}

	// GPS-only updates must not touch or detach the category spec.
	response := updateAssetWithState(t, state, `{"latitude":13,"longitude":100}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if len(state.specStatements) != 0 {
		t.Fatalf("no spec statements expected, got: %v", state.specStatements)
	}
	if !strings.Contains(response.Body.String(), `"spec_transformer_id":9`) {
		t.Fatalf("spec link should be preserved, body: %s", response.Body.String())
	}
}

func TestUpdateAssetPersistsPaddleWheelFlowRate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(9)}

	response := updateAssetWithState(t, state,
		`{"category_id":9,"spec_paddle_wheel":{"flow_rate":"1200","rpm_energy_source":"90 RPM; 220 V; Phase 3"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_paddle_wheels`") != 1 {
		t.Fatalf("expected paddle-wheel spec insert, statements: %v", state.specStatements)
	}
	if !strings.Contains(state.specStatements[0], "`flow_rate`") {
		t.Fatalf("expected flow_rate column in paddle-wheel insert, statement: %s", state.specStatements[0])
	}
	if !strings.Contains(response.Body.String(), `"flow_rate":"1200"`) {
		t.Fatalf("response should include paddle-wheel flow rate, body: %s", response.Body.String())
	}
}

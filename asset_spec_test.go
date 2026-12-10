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

func TestCreateJockeyPumpAsset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{}
	conn := sql.OpenDB(recordTestConnector{state})
	t.Cleanup(func() { conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/asset", (&AssetHandler{DB: db}).CreateAsset)
	request := httptest.NewRequest("POST", "/asset", strings.NewReader(
		`{"category_id":15,"spec_pump":{"pump_application":"ปั๊มจ็อกกี้","jockey_pump_brand":"Pump","jockey_pump_model":"J1","jockey_pump_power":0,"jockey_pump_power_unit":"kW"}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 201 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"jockey_pump_brand", "jockey_pump_model", "jockey_pump_power", "jockey_pump_power_unit"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"spec_pump_id":7`, `"jockey_pump_brand":"Pump"`, `"jockey_pump_model":"J1"`, `"jockey_pump_power":0`, `"jockey_pump_power_unit":"kW"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateJockeyPumpAsset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(15)}
	response := updateAssetWithState(t, state,
		`{"category_id":15,"spec_pump_id":45,"spec_pump":{"id":45,"pump_application":"ปั๊มจ็อกกี้","jockey_pump_brand":"Pump","jockey_pump_model":"J1","jockey_pump_power":5.5,"jockey_pump_power_unit":"HP","jockey_pump_specs":"legacy"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "UPDATE `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec update, statements: %v", state.specStatements)
	}
	for _, value := range []string{`"spec_pump_id":45`, `"jockey_pump_power":5.5`, `"jockey_pump_specs":"legacy"`, `"jockey_pump_power_unit":"HP"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsSuppressionFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(14)}
	response := updateAssetWithState(t, state,
		`{"category_id":14,"spec_fire_alarm":{"system_type":"ดับเพลิงชะลอ","fcp_brand":"FCP","fcp_model":"M1","cabinet_count":0,"annunciator_brand":"Annunciator","battery_specs":"48V"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_fire_alarms`") != 1 {
		t.Fatalf("expected fire alarm spec insert, statements: %v", state.specStatements)
	}
	for _, value := range []string{`"system_type":"ดับเพลิงชะลอ"`, `"fcp_brand":"FCP"`, `"fcp_model":"M1"`, `"cabinet_count":0`, `"annunciator_brand":"Annunciator"`, `"battery_specs":"48V"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsFireAlarmFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(13)}
	response := updateAssetWithState(t, state,
		`{"category_id":13,"spec_fire_alarm":{"system_type":"แจ้งเหตุเพลิงไหม้","fcp_brand":"FCP","fcp_model":"M1","cabinet_count":0,"annunciator_brand":"Annunciator","battery_specs":"24V"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_fire_alarms`") != 1 {
		t.Fatalf("expected fire alarm spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"system_type", "fcp_brand", "fcp_model", "cabinet_count", "annunciator_brand", "battery_specs"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"fcp_brand":"FCP"`, `"fcp_model":"M1"`, `"cabinet_count":0`, `"annunciator_brand":"Annunciator"`, `"battery_specs":"24V"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsElectricPumpFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(12)}
	response := updateAssetWithState(t, state,
		`{"category_id":12,"spec_pump":{"pump_application":"สูบน้ำไฟฟ้า","drive_type":"Electric","motor_brand":"Motor","motor_model":"M1","power_rating":0,"power_rating_unit":"kW","pump_brand":"Pump","pump_model":"P1","flow_rate_min":0,"flow_rate_max":100,"flow_rate_unit":"gpm","flow_rate":"1200","motor_rpm":"1450"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"pump_application", "drive_type", "motor_brand", "motor_model", "power_rating", "power_rating_unit", "pump_brand", "pump_model", "flow_rate_min", "flow_rate_max", "flow_rate_unit", "flow_rate", "motor_rpm"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"power_rating":0`, `"power_rating_unit":"kW"`, `"flow_rate_min":0`, `"flow_rate_max":100`, `"flow_rate":"1200"`, `"motor_rpm":"1450"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsEngineDrivenPumpFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(11)}
	response := updateAssetWithState(t, state,
		`{"category_id":11,"spec_pump":{"pump_application":"สูบน้ำเครื่องยนต์","drive_type":"Diesel","motor_brand":"Motor","motor_model":"D1","power_rating":0,"power_rating_unit":"kW","pump_brand":"Pump","pump_model":"P1","flow_rate_min":0,"flow_rate_max":100,"flow_rate_unit":"gpm","battery_units":0,"battery_brand":"Battery","battery_model":"B1","battery_voltage":0,"battery_capacity":0}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"motor_brand", "motor_model", "power_rating", "power_rating_unit", "pump_brand", "pump_model", "flow_rate_min", "flow_rate_max", "flow_rate_unit", "battery_units", "battery_brand", "battery_model", "battery_voltage", "battery_capacity"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"power_rating":0`, `"power_rating_unit":"kW"`, `"flow_rate_min":0`, `"flow_rate_max":100`, `"battery_units":0`, `"battery_voltage":0`, `"battery_capacity":0`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsSprinklerFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(10)}
	response := updateAssetWithState(t, state,
		`{"category_id":10,"spec_pump":{"type":"","pump_application":"สปริงเกอร์","drive_type":"Electric","motor_brand":"Motor","motor_model":"M1","power_rating":0,"power_rating_unit":"kW","power_unit":"HP","pump_brand":"Pump","pump_model":"P1","flow_rate":"10-100","flow_rate_min":10,"flow_rate_max":100,"flow_rate_unit":"gpm"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"type", "pump_application", "drive_type", "motor_brand", "motor_model", "power_rating", "power_rating_unit", "power_unit", "pump_brand", "pump_model", "flow_rate", "flow_rate_min", "flow_rate_max", "flow_rate_unit"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"type":""`, `"power_rating":0`, `"power_rating_unit":"kW"`, `"power_unit":"HP"`, `"flow_rate":"10-100"`, `"flow_rate_min":10`, `"flow_rate_max":100`, `"flow_rate_unit":"gpm"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsPaddleWheelFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(9)}

	response := updateAssetWithState(t, state,
		`{"category_id":9,"spec_paddle_wheel":{"power_type":"Electric","unit_number":0,"motor_brand":"Motor","motor_model":"M1","power_rating":"9.5","power_rating_unit":"kW","energy_source_rpm":"90","voltage":"220","phase":"3","model":"Old model","power_unit":"HP","flow_rate":"1200","rpm_energy_source":"90 RPM; 220 V; Phase 3"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_paddle_wheels`") != 1 {
		t.Fatalf("expected paddle-wheel spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"power_type", "unit_number", "motor_brand", "motor_model", "power_rating", "power_rating_unit", "energy_source_rpm", "voltage", "phase", "flow_rate", "rpm_energy_source"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"unit_number":0`, `"motor_model":"M1"`, `"power_rating_unit":"kW"`, `"energy_source_rpm":"90"`, `"voltage":"220"`, `"phase":"3"`, `"rpm_energy_source":"90 RPM; 220 V; Phase 3"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsClearedPaddleWheelFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(9)}
	response := updateAssetWithState(t, state,
		`{"category_id":9,"spec_paddle_wheel":{"motor_model":"","power_rating_unit":"","energy_source_rpm":"","voltage":"","phase":""}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	for _, field := range []string{"motor_model", "power_rating_unit", "energy_source_rpm", "voltage", "phase"} {
		if !strings.Contains(response.Body.String(), `"`+field+`":""`) {
			t.Errorf("missing explicitly empty %s in %s", field, response.Body.String())
		}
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

func TestUpdateAssetPersistsSubmersiblePumpSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(8)}

	response := updateAssetWithState(t, state,
		`{"category_id":8,"spec_pump":{"pump_application":"ปั้มจุ่ม","drive_type":"Electric","location_point":"B1","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_rating":0,"power_rating_unit":"kW","flow_rate_min":10,"flow_rate_max":100,"flow_rate_unit":"m3/hr"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"location_point", "unit_number", "motor_brand", "motor_model", "power_rating", "power_rating_unit", "flow_rate_min", "flow_rate_max", "flow_rate_unit"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"location_point":"B1"`, `"power_rating":0`, `"power_rating_unit":"kW"`, `"flow_rate_min":10`, `"flow_rate_max":100`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsAerationPumpSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(7)}

	response := updateAssetWithState(t, state,
		`{"category_id":7,"spec_pump":{"pump_application":"เติมอากาศ","drive_type":"Electric","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_hp":0,"blower_brand":"Blower","blower_model":"B1","air_flow_capacity":123.5,"air_flow_capacity_unit":"m3/hr"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"unit_number", "motor_brand", "motor_model", "power_hp", "blower_brand", "blower_model", "air_flow_capacity", "air_flow_capacity_unit"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"power_hp":0`, `"blower_brand":"Blower"`, `"air_flow_capacity":123.5`, `"air_flow_capacity_unit":"m3/hr"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsFirePumpSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(6)}

	response := updateAssetWithState(t, state,
		`{"category_id":6,"spec_pump":{"pump_application":"ดับเพลิง","drive_type":"Diesel","diesel_engine_brand":"Engine","diesel_engine_model":"D1","diesel_engine_power":0,"diesel_engine_power_unit":"kW","fire_pump_brand":"Pump","fire_pump_model":"F1","flow_rate":"12.5","flow_rate_unit":"gpm","battery_units":0,"battery_brand":"Battery","battery_model":"B1","battery_voltage":12,"battery_capacity":100}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"diesel_engine_brand", "diesel_engine_model", "diesel_engine_power", "diesel_engine_power_unit", "fire_pump_brand", "fire_pump_model", "flow_rate", "flow_rate_unit", "battery_units", "battery_brand", "battery_model", "battery_voltage", "battery_capacity"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"diesel_engine_power":0`, `"fire_pump_brand":"Pump"`, `"flow_rate":"12.5"`, `"battery_units":0`, `"battery_voltage":12`, `"battery_capacity":100`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsDeliveryPumpSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(4)}

	response := updateAssetWithState(t, state,
		`{"category_id":4,"spec_pump":{"pump_application":"ส่งน้ำ","drive_type":"Electric","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_hp":0,"pump_brand":"Pump","pump_model":"P1","flow_rate_min":10,"flow_rate_max":100,"flow_rate_unit":"m3/hr"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}

	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	for _, field := range []string{"unit_number", "motor_brand", "motor_model", "power_hp", "pump_brand", "pump_model", "flow_rate_min", "flow_rate_max", "flow_rate_unit", "pump_application", "drive_type"} {
		if !strings.Contains(state.specStatements[0], "`"+field+"`") {
			t.Errorf("missing column %s in %s", field, state.specStatements[0])
		}
	}
	for _, value := range []string{`"unit_number":2`, `"power_hp":0`, `"flow_rate_min":10`, `"flow_rate_max":100`, `"flow_rate_unit":"m3/hr"`, `"drive_type":"Electric"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

func TestUpdateAssetPersistsBoosterPumpTankUnit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{assetCategoryID: int64(5)}

	response := updateAssetWithState(t, state,
		`{"category_id":5,"spec_pump":{"pump_application":"เพิ่มแรงดัน","drive_type":"Electric","unit_number":3,"motor_brand":"Motor","motor_model":"M1","power_hp":5,"pump_brand":"Pump","pump_model":"P1","flow_rate_min":10,"flow_rate_max":100,"flow_rate_unit":"m3/hr","pressure_tank_capacity":"150.50","pressure_tank_capacity_unit":"gal"}}`)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if countSpecStatements(state, "INSERT INTO `spec_pumps`") != 1 {
		t.Fatalf("expected pump spec insert, statements: %v", state.specStatements)
	}
	if !strings.Contains(state.specStatements[0], "`pressure_tank_capacity_unit`") {
		t.Fatalf("missing tank unit column in %s", state.specStatements[0])
	}
	for _, value := range []string{`"pressure_tank_capacity":"150.50"`, `"pressure_tank_capacity_unit":"gal"`, `"drive_type":"Electric"`} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %s in %s", value, response.Body.String())
		}
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestAssetRoundTripMySQL(t *testing.T) {
	dsn := os.Getenv("ASSET_ROUNDTRIP_TEST_DSN")
	if dsn == "" {
		t.Skip("set ASSET_ROUNDTRIP_TEST_DSN to an isolated cmms_asset_roundtrip_test database")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.DBName != "cmms_asset_roundtrip_test" {
		t.Fatal("integration test requires the dedicated cmms_asset_roundtrip_test database")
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
		&SpecElectricalPanel{}, &SpecFireAlarm{}, &SpecPump{}, &SpecPaddleWheel{}, &Asset{}); err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { _ = tx.Rollback().Error })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := &AssetHandler{DB: tx}
	router.POST("/asset", handler.CreateAsset)
	router.PUT("/asset/:asset_id", handler.UpdateAsset)
	router.GET("/asset/:asset_id", handler.GetAsset)
	router.GET("/asset/code/:equipment_code", handler.GetAssetByEquipmentCode)

	tests := []struct {
		name, spec, updateField string
		fields                  string
	}{
		{"หม้อแปลง", "spec_transformer", "transformer_type", `{"transformer_type":"Oil","rated_capacity_kva":"100","unit_of_capacity":"kVA","hv_protection_equipment":"RMU"}`},
		{"ตู้ไฟฟ้า", "spec_electrical_panel", "brand", `{"main_type":"MCCB","brand":"Panel","rate_current":400,"unit_rate_current":"A","in_iu":"400 A","ue":"415 V","icu":"50 kA","ics":"25 kA","icw":"10 kA","uimp":"8 kV","hz":"60Hz","cat_type":"B","l_setting":"0.8","time_of_l":"10 s","s_setting":"2"}`},
		{"เครื่องกำเนิดไฟฟ้า", "spec_generator", "engine_brand", `{"engine_brand":"Engine","engine_model":"GX","engine_power_hp":150,"engine_power_kw":110,"alternator_brand":"Alt","alternator_model":"A1","base_rating_kva":125,"base_rating_kw":100,"fuel_tank_capacity":500,"battery_units":2,"battery_brand":"Battery","battery_model":"B1","battery_voltage":12,"battery_capacity":100}`},
		{"ปั้มส่งน้ำ", "spec_pump", "motor_brand", `{"pump_application":"ส่งน้ำ","drive_type":"Electric","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_hp":4,"pump_brand":"Pump","pump_model":"P1","flow_rate_min":40,"flow_rate_max":80,"flow_rate_unit":"m3/hr"}`},
		{"ปั้มเพิ่มแรงดัน", "spec_pump", "motor_brand", `{"pump_application":"เพิ่มแรงดัน","drive_type":"Electric","unit_number":3,"motor_brand":"Motor","motor_model":"M1","power_hp":5,"pump_brand":"Pump","pump_model":"P1","flow_rate_min":50,"flow_rate_max":100,"flow_rate_unit":"m3/hr","pressure_tank_capacity":"300.5","pressure_tank_capacity_unit":"L"}`},
		{"ปั้มดับเพลิง", "spec_pump", "diesel_engine_brand", `{"pump_application":"ดับเพลิง","drive_type":"Diesel","diesel_engine_brand":"Engine","diesel_engine_model":"D1","diesel_engine_power":60,"diesel_engine_power_unit":"kW","fire_pump_brand":"Pump","fire_pump_model":"P1","flow_rate":"600.5","flow_rate_unit":"m3/hr","battery_units":2,"battery_brand":"Battery","battery_model":"B1","battery_voltage":12,"battery_capacity":100}`},
		{"ปั้มเติมอากาศ", "spec_pump", "motor_brand", `{"pump_application":"เติมอากาศ","drive_type":"Electric","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_hp":7,"blower_brand":"Blower","blower_model":"B1","air_flow_capacity":700.5,"air_flow_capacity_unit":"m3/hr"}`},
		{"ปั้มจุ่ม", "spec_pump", "motor_brand", `{"pump_application":"ปั้มจุ่ม","drive_type":"Electric","location_point":"บ่อ A","unit_number":3,"motor_brand":"Motor","motor_model":"M1","power_rating":8.5,"power_rating_unit":"kW","flow_rate_min":100,"flow_rate_max":800,"flow_rate_unit":"m3/hr"}`},
		{"กังหันตีน้ำ", "spec_paddle_wheel", "motor_brand", `{"power_type":"Electric","unit_number":2,"motor_brand":"Motor","motor_model":"M1","power_rating":"9.5","power_rating_unit":"kW","energy_source_rpm":"90","voltage":"220","phase":"3"}`},
		{"สปริงเกอร์", "spec_pump", "motor_brand", `{"pump_application":"สปริงเกอร์","drive_type":"Electric","type":"Spray","motor_brand":"Motor","motor_model":"M1","power_rating":10.5,"power_rating_unit":"kW","pump_brand":"Pump","pump_model":"P1","flow_rate_min":100,"flow_rate_max":200,"flow_rate_unit":"m3/hr"}`},
		{"สูบน้ำระบบเครื่องยนต์", "spec_pump", "motor_brand", `{"pump_application":"สูบน้ำเครื่องยนต์","drive_type":"Diesel","motor_brand":"Motor","motor_model":"M1","power_rating":110.5,"power_rating_unit":"kW","pump_brand":"Pump","pump_model":"P1","flow_rate_min":0,"flow_rate_max":200,"flow_rate_unit":"m3/hr","battery_units":2,"battery_brand":"Battery","battery_model":"B1","battery_voltage":12.5,"battery_capacity":100}`},
		{"สูบน้ำระบบไฟฟ้า", "spec_pump", "motor_brand", `{"pump_application":"สูบน้ำไฟฟ้า","drive_type":"Electric","motor_brand":"Motor","motor_model":"M1","power_rating":12.5,"power_rating_unit":"kW","pump_brand":"Pump","pump_model":"P1","flow_rate_min":0,"flow_rate_max":1200,"flow_rate_unit":"m3/hr"}`},
		{"แจ้งเหตุเพลิงไหม้", "spec_fire_alarm", "fcp_brand", `{"system_type":"แจ้งเหตุเพลิงไหม้","fcp_brand":"FCP","fcp_model":"F1","cabinet_count":13,"annunciator_brand":"Brand","battery_specs":"24V"}`},
		{"ดับเพลิงชะลอน้ำ", "spec_fire_alarm", "fcp_brand", `{"system_type":"ดับเพลิงชะลอ","fcp_brand":"FCP","fcp_model":"F1","cabinet_count":14,"annunciator_brand":"Brand","battery_specs":"48V"}`},
		{"ปั๊มจ็อกกี้", "spec_pump", "jockey_pump_brand", `{"pump_application":"ปั๊มจ็อกกี้","drive_type":"","jockey_pump_brand":"Pump","jockey_pump_model":"J1","jockey_pump_power":5.5,"jockey_pump_power_unit":"kW"}`},
	}

	request := func(t *testing.T, method, path string, body any, status int) map[string]any {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: status=%d body=%s", method, path, response.Code, response.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			categoryID := uint(i + 1)
			if err := tx.Create(&Category{ID: categoryID, Name: tc.name}).Error; err != nil {
				t.Fatal(err)
			}
			fields := map[string]any{}
			if err := json.Unmarshal([]byte(tc.fields), &fields); err != nil {
				t.Fatal(err)
			}
			code := fmt.Sprintf("ROUNDTRIP-%02d", categoryID)
			payload := map[string]any{"category_id": categoryID, "equipment_code": code, tc.spec: fields}
			created := request(t, http.MethodPost, "/asset", payload, http.StatusCreated)
			id, ok := created["id"].(float64)
			if !ok || id == 0 {
				t.Fatalf("missing asset id in create response: %v", created)
			}
			specID, ok := created[tc.spec+"_id"].(float64)
			if !ok || specID == 0 {
				t.Fatalf("missing spec id in create response: %v", created)
			}
			check := func(asset map[string]any) {
				t.Helper()
				if asset["category_id"] != float64(categoryID) || asset["equipment_code"] != code || asset[tc.spec+"_id"] != specID {
					t.Fatalf("incorrect asset linkage: %v", asset)
				}
				spec, ok := asset[tc.spec].(map[string]any)
				if !ok || spec["id"] != specID {
					t.Fatalf("missing linked spec: %v", asset)
				}
				for key, expected := range fields {
					if !reflect.DeepEqual(spec[key], expected) {
						t.Errorf("%s: got %#v, want %#v", key, spec[key], expected)
					}
				}
			}
			path := fmt.Sprintf("/asset/%.0f", id)
			check(request(t, http.MethodGet, path, nil, http.StatusOK))
			check(request(t, http.MethodGet, "/asset/code/"+code, nil, http.StatusOK))
			fields[tc.updateField] = "Updated"
			fields["id"] = specID
			payload[tc.spec+"_id"] = specID
			request(t, http.MethodPut, path, payload, http.StatusOK)
			check(request(t, http.MethodGet, path, nil, http.StatusOK))
			if categoryID == 3 {
				fields["battery_units"] = float64(0)
				request(t, http.MethodPut, path, payload, http.StatusOK)
				check(request(t, http.MethodGet, path, nil, http.StatusOK))
				fields["battery_units"] = nil
				request(t, http.MethodPut, path, payload, http.StatusOK)
				delete(fields, "battery_units")
				cleared := request(t, http.MethodGet, path, nil, http.StatusOK)
				check(cleared)
				if _, exists := cleared[tc.spec].(map[string]any)["battery_units"]; exists {
					t.Fatal("cleared battery count should be null")
				}
				if err := tx.Exec("UPDATE spec_generators SET battery_units = 1.5 WHERE id = ?", specID).Error; err != nil {
					t.Fatal(err)
				}
				request(t, http.MethodGet, path, nil, http.StatusInternalServerError)
			}
		})
	}
}

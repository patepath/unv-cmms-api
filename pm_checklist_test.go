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

func TestPMChecklistRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := &recordTestDB{recordType: "PM"}
	conn := sql.OpenDB(recordTestConnector{state})
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := &ServiceRecordHandler{DB: db}
	router := gin.New()
	router.PUT("/records/:id", handler.UpdateServiceRecord)
	router.GET("/records/:id", handler.GetServiceRecord)
	call := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/records/5", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	body := `{"pmChecklist":{"formCode":"FO-BGM-MAN-07","formName":"เครื่องกำเนิดไฟฟ้า","items":[{"id":"1.1","group":"ทั่วไป","title":"ตรวจรอบ","criteria":"1500 RPM","status":"abnormal","measuredValue":"1200 RPM","remarks":"ตรวจซ่อม"}]}}`
	if res := call("PUT", body); res.Code != 200 {
		t.Fatalf("save: %d %s", res.Code, res.Body)
	}
	if state.recordChecklist == nil {
		t.Fatal("checklist was not persisted")
	}
	if res := call("PUT", `{"workLog":"เพิ่มเติม"}`); res.Code != 200 {
		t.Fatalf("unrelated update: %d %s", res.Code, res.Body)
	}
	res := call("GET", "")
	var record ServiceRecord
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &record) != nil ||
		record.PMChecklist == nil || record.PMChecklist.Items[0].MeasuredValue != "1200 RPM" ||
		record.PMChecklist.Items[0].Status != "abnormal" || record.PMChecklist.Items[0].Remarks != "ตรวจซ่อม" {
		t.Fatalf("round trip: %d %s", res.Code, res.Body)
	}
	writes := state.writes
	for _, invalid := range []string{
		strings.Replace(body, "FO-BGM-MAN-07", "FO-BGM-MAN-08", 1),
		strings.Replace(body, "abnormal", "unknown", 1),
	} {
		if res := call("PUT", invalid); res.Code != 400 {
			t.Fatalf("invalid checklist accepted: %d %s", res.Code, res.Body)
		}
	}
	state.recordType = "OM"
	state.recordChecklist = nil
	if res := call("PUT", body); res.Code != 400 {
		t.Fatalf("OM checklist accepted: %d %s", res.Code, res.Body)
	}
	state.recordType = "PM"
	state.completed = true
	if res := call("PUT", body); res.Code != 409 || state.writes != writes {
		t.Fatalf("completed record changed: %d %s", res.Code, res.Body)
	}
}

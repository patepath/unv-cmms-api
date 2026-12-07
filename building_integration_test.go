package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestBuildingSoftDeleteMySQL(t *testing.T) {
	dsn := os.Getenv("CMMS_BUILDING_TEST_DSN")
	if dsn == "" {
		t.Skip("CMMS_BUILDING_TEST_DSN must point to an empty dedicated test database")
	}
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tables, err := db.Migrator().GetTables()
	if err != nil || len(tables) != 0 {
		t.Fatalf("test database must be empty: tables=%v error=%v", tables, err)
	}
	if err := db.Exec(`CREATE TABLE buildings (
		id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, code VARCHAR(20),
		name VARCHAR(255) NOT NULL, created_at DATETIME(3)
	) ENGINE=InnoDB`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO buildings (code, name) VALUES ('B1', 'hidden'), ('B2', 'visible')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&Category{}, &Brand{}, &Building{}, &Asset{}); err != nil {
		t.Fatal(err)
	}
	var buildings []Building
	if err := db.Order("id").Find(&buildings).Error; err != nil || len(buildings) != 2 {
		t.Fatalf("migration hid existing buildings: %v %v", buildings, err)
	}
	category := Category{Name: "Pump"}
	if err := db.Create(&category).Error; err != nil {
		t.Fatal(err)
	}
	asset := Asset{EquipmentCode: "A1", CategoryID: &category.ID, Buildings: buildings}
	if err := db.Create(&asset).Error; err != nil {
		t.Fatal(err)
	}
	buildingHandler := &BuildingHandler{DB: db}
	assetHandler := &AssetHandler{DB: db}
	router := gin.New()
	router.GET("/building", buildingHandler.GetBuildings)
	router.GET("/building/id/:id", buildingHandler.GetBuildingByID)
	router.GET("/building/:building_code", buildingHandler.GetBuilding)
	router.PUT("/building/id/:id", buildingHandler.UpdateBuildingByID)
	router.PUT("/building/:building_code", buildingHandler.UpdateBuilding)
	router.DELETE("/building/id/:id", buildingHandler.DeleteBuilding)
	router.GET("/asset", assetHandler.GetAssets)
	router.GET("/asset/:asset_id", assetHandler.GetAsset)
	router.GET("/asset/code/:equipment_code", assetHandler.GetAssetByEquipmentCode)
	router.GET("/asset/category/:category_id", assetHandler.GetAssetsByCategory)
	router.POST("/asset", assetHandler.CreateAsset)
	router.PUT("/asset/:asset_id", assetHandler.UpdateAsset)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	deletedID := buildings[0].ID
	res := call(http.MethodGet, fmt.Sprintf("/building/id/%d", buildings[1].ID), "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"code":"B2"`) {
		t.Fatalf("building lookup by ID: %d %s", res.Code, res.Body)
	}
	res = call(http.MethodPut, fmt.Sprintf("/building/id/%d", buildings[1].ID), `{"code":"B2","name":"updated by ID"}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"name":"updated by ID"`) {
		t.Fatalf("building update by ID: %d %s", res.Code, res.Body)
	}
	res = call(http.MethodDelete, fmt.Sprintf("/building/id/%d", deletedID), "")
	if res.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", res.Code, res.Body)
	}
	var deleted Building
	if err := db.Unscoped().First(&deleted, deletedID).Error; err != nil || !deleted.DeletedAt.Valid {
		t.Fatalf("building was not marked deleted: %+v %v", deleted, err)
	}
	for _, path := range []string{"/building", "/asset", fmt.Sprintf("/asset/%d", asset.ID), "/asset/code/A1", fmt.Sprintf("/asset/category/%d", category.ID)} {
		res = call(http.MethodGet, path, "")
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "hidden") || !strings.Contains(res.Body.String(), "visible") {
			t.Errorf("%s: %d %s", path, res.Code, res.Body)
		}
	}
	if res = call(http.MethodGet, "/building/B1", ""); res.Code != http.StatusNotFound {
		t.Fatalf("deleted building lookup: %d %s", res.Code, res.Body)
	}
	if res = call(http.MethodPut, "/building/B1", `{"name":"restored"}`); res.Code != http.StatusNotFound {
		t.Fatalf("deleted building update: %d %s", res.Code, res.Body)
	}
	if res = call(http.MethodGet, fmt.Sprintf("/building/id/%d", deletedID), ""); res.Code != http.StatusNotFound {
		t.Fatalf("deleted building lookup by ID: %d %s", res.Code, res.Body)
	}
	if res = call(http.MethodPut, fmt.Sprintf("/building/id/%d", deletedID), `{"name":"restored"}`); res.Code != http.StatusNotFound {
		t.Fatalf("deleted building update by ID: %d %s", res.Code, res.Body)
	}
	if res = call(http.MethodDelete, fmt.Sprintf("/building/id/%d", deletedID), ""); res.Code != http.StatusNotFound {
		t.Fatalf("repeated delete: %d %s", res.Code, res.Body)
	}
	if res = call(http.MethodDelete, "/building/id/invalid", ""); res.Code != http.StatusBadRequest {
		t.Fatalf("invalid ID: %d %s", res.Code, res.Body)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		path := "/asset"
		if method == http.MethodPut {
			path = fmt.Sprintf("/asset/%d", asset.ID)
		}
		res = call(method, path, fmt.Sprintf(`{"building_ids":[%d]}`, deletedID))
		if res.Code != http.StatusBadRequest {
			t.Fatalf("link deleted building %s: %d %s", method, res.Code, res.Body)
		}
	}
	res = call(http.MethodPut, fmt.Sprintf("/asset/%d", asset.ID), fmt.Sprintf(`{"location":"updated","building_ids":[%d]}`, buildings[1].ID))
	if res.Code != http.StatusOK {
		t.Fatalf("retain active building: %d %s", res.Code, res.Body)
	}
	var retained int64
	if err := db.Table("asset_buildings").Where("asset_id = ?", asset.ID).Count(&retained).Error; err != nil || retained != 2 {
		t.Fatalf("links not retained: %d %v", retained, err)
	}
	res = call(http.MethodPut, fmt.Sprintf("/asset/%d", asset.ID), `{"location":"updated","building_ids":[]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("update asset: %d %s", res.Code, res.Body)
	}
	var links []struct{ BuildingID uint }
	if err := db.Table("asset_buildings").Where("asset_id = ?", asset.ID).Find(&links).Error; err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].BuildingID != deletedID {
		t.Fatalf("deleted building link not preserved or active link not removed: %+v", links)
	}
	res = call(http.MethodGet, fmt.Sprintf("/asset/%d", asset.ID), "")
	var updated Asset
	if err := json.Unmarshal(res.Body.Bytes(), &updated); err != nil || len(updated.Buildings) != 0 || updated.Location != "updated" {
		t.Fatalf("updated asset: %d %s (%v)", res.Code, res.Body, err)
	}
	if err := db.Unscoped().Model(&Building{}).Where("id = ?", deletedID).Update("deleted_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	res = call(http.MethodGet, fmt.Sprintf("/asset/%d", asset.ID), "")
	if !strings.Contains(res.Body.String(), "hidden") {
		t.Fatalf("restored building link missing: %d %s", res.Code, res.Body)
	}
}

package main

import (
	"errors"
	"log"
	"math"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AssetHandler struct {
	DB *gorm.DB
}

func validGPSCoordinates(latitude, longitude *float64) bool {
	if latitude == nil || longitude == nil {
		return latitude == nil && longitude == nil
	}
	return *latitude >= -90 && *latitude <= 90 && *longitude >= -180 && *longitude <= 180
}

func workDistanceMeters(db *gorm.DB, assetID *uint64, latitude, longitude *float64) (*float64, error) {
	if assetID == nil || latitude == nil || longitude == nil {
		return nil, nil
	}
	var asset Asset
	if err := db.Select("id", "latitude", "longitude").First(&asset, *assetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		log.Printf("work GPS asset lookup failed: %v", err)
		return nil, err
	}
	if asset.Latitude == nil || asset.Longitude == nil ||
		!validGPSCoordinates(asset.Latitude, asset.Longitude) {
		return nil, nil
	}
	const radians = math.Pi / 180
	dLat := (*latitude - *asset.Latitude) * radians
	dLon := (*longitude - *asset.Longitude) * radians
	a := math.Pow(math.Sin(dLat/2), 2) +
		math.Cos(*asset.Latitude*radians)*math.Cos(*latitude*radians)*math.Pow(math.Sin(dLon/2), 2)
	distance := 2 * 6371000 * math.Asin(math.Sqrt(math.Min(1, a)))
	return &distance, nil
}

func (h *AssetHandler) GetAssetsByCategory(c *gin.Context) {
	categoryID := c.Param("category_id")
	var assets []Asset

	if err := h.DB.Preload("Category").
		Preload("Brand.Category").
		Preload("Buildings").
		Preload("SpecTransformer").
		Preload("SpecGenerator").
		Preload("SpecElectricalPanel").
		Preload("SpecFireAlarm").
		Preload("SpecPump").
		Preload("SpecPaddleWheel").
		Where("category_id = ?", categoryID).
		Find(&assets).Error; err != nil {
		c.JSON(500, gin.H{"error": "Failed to fetch assets by category"})
		return
	}

	c.JSON(200, assets)
}

func (h *AssetHandler) GetAssetByEquipmentCode(c *gin.Context) {
	equipmentCode := c.Param("equipment_code")
	var asset Asset

	if err := h.DB.Preload("SpecTransformer").
		Preload("SpecGenerator").
		Preload("SpecElectricalPanel").
		Preload("SpecFireAlarm").
		Preload("SpecPump").
		Preload("SpecPaddleWheel").
		Preload("Buildings").
		Preload("Category").
		Preload("Brand.Category").
		Where("equipment_code = ?", equipmentCode).
		First(&asset).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(404, gin.H{"error": "Asset not found"})
			return
		}
		c.JSON(500, gin.H{"error": "Failed to fetch asset by equipment code"})
		return
	}

	c.JSON(200, asset)
}

func (h *AssetHandler) GetAssets(c *gin.Context) {
	var assets []Asset

	if err := h.DB.Preload("SpecTransformer").
		Preload("SpecGenerator").
		Preload("SpecElectricalPanel").
		Preload("SpecFireAlarm").
		Preload("SpecPump").
		Preload("SpecPaddleWheel").
		Preload("Buildings").
		Preload("Category").
		Preload("Brand.Category").
		Order("equipment_code ASC").
		Find(&assets).Error; err != nil {
		c.JSON(500, gin.H{"error": "Failed to fetch assets"})
		return
	}

	c.JSON(200, assets)
}

func (h *AssetHandler) GetAsset(c *gin.Context) {
	assetID := c.Param("asset_id")

	var asset Asset
	if err := h.DB.Preload("SpecTransformer").
		Preload("SpecGenerator").
		Preload("SpecElectricalPanel").
		Preload("SpecFireAlarm").
		Preload("SpecPump").
		Preload("SpecPaddleWheel").
		Preload("Buildings").
		Preload("Category").
		Preload("Brand.Category").
		First(&asset, "id = ?", assetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(404, gin.H{"error": "Asset not found"})
		} else {
			c.JSON(500, gin.H{"error": "Failed to fetch asset"})
		}
		return
	}

	c.JSON(200, asset)
}

func (h *AssetHandler) CreateAsset(c *gin.Context) {
	var asset Asset
	if err := c.ShouldBindJSON(&asset); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	if !validGPSCoordinates(asset.Latitude, asset.Longitude) {
		c.JSON(400, gin.H{"error": "Invalid GPS coordinates"})
		return
	}

	err := h.DB.Transaction(func(tx *gorm.DB) error {
		buildings, err := getBuildings(tx, asset.BuildingIDs)
		if err != nil {
			return err
		}
		if err := saveSpecialSpecs(tx, &asset); err != nil {
			return err
		}
		if err := tx.Omit("Buildings", "SpecTransformer", "SpecGenerator", "SpecElectricalPanel", "SpecFireAlarm", "SpecPump", "SpecPaddleWheel").Create(&asset).Error; err != nil {
			return err
		}
		return tx.Model(&asset).Association("Buildings").Replace(buildings)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(400, gin.H{"error": "One or more buildings were not found"})
		return
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "Failed to create asset"})
		return
	}

	c.JSON(201, asset)
}

func (h *AssetHandler) UpdateAsset(c *gin.Context) {
	assetID := c.Param("asset_id")

	var asset Asset
	if err := h.DB.First(&asset, "id = ?", assetID).Error; err != nil {
		c.JSON(404, gin.H{"error": "Asset not found"})
		return
	}
	previousSpecIDs := snapshotSpecIDs(&asset)

	if err := c.ShouldBindJSON(&asset); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	if !validGPSCoordinates(asset.Latitude, asset.Longitude) {
		c.JSON(400, gin.H{"error": "Invalid GPS coordinates"})
		return
	}

	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var buildings []Building
		if asset.BuildingIDs != nil {
			var err error
			buildings, err = getBuildings(tx, asset.BuildingIDs)
			if err != nil {
				return err
			}
		}
		if err := saveSpecialSpecs(tx, &asset); err != nil {
			return err
		}
		if err := tx.Omit("Buildings", "SpecTransformer", "SpecGenerator", "SpecElectricalPanel", "SpecFireAlarm", "SpecPump", "SpecPaddleWheel").Save(&asset).Error; err != nil {
			return err
		}
		// A machine has exactly one category; drop specs left over from the previous category.
		if err := deleteOrphanedSpecs(tx, previousSpecIDs, &asset); err != nil {
			return err
		}
		if asset.BuildingIDs != nil {
			// Keep links to soft-deleted buildings that are no longer sent by clients.
			query := "DELETE FROM asset_buildings WHERE asset_id = ? AND building_id IN (SELECT id FROM buildings WHERE deleted_at IS NULL)"
			args := []interface{}{asset.ID}
			if len(asset.BuildingIDs) > 0 {
				query += " AND building_id NOT IN ?"
				args = append(args, asset.BuildingIDs)
			}
			if err := tx.Exec(query, args...).Error; err != nil {
				return err
			}
			return tx.Model(&asset).Association("Buildings").Append(buildings)
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(400, gin.H{"error": "One or more buildings were not found"})
		return
	}
	if err != nil {
		c.JSON(500, gin.H{"error": "Failed to update asset"})
		return
	}

	c.JSON(200, asset)
}

func (h *AssetHandler) DeleteAsset(c *gin.Context) {
	assetID := c.Param("asset_id")

	if err := h.DB.Delete(&Asset{}, "id = ?", assetID).Error; err != nil {
		c.JSON(500, gin.H{"error": "Failed to delete asset"})
		return
	}

	c.JSON(200, gin.H{"message": "Asset deleted successfully"})
}

func isPumpCategory(category uint) bool {
	switch category {
	case 4, 5, 6, 7, 8, 10, 11, 12, 15:
		return true
	}
	return false
}

// saveSpecialSpecs detaches spec links that do not belong to the asset's
// current category (a machine has exactly one category) and creates or
// updates the spec record for the current category when the client sent one.
func saveSpecialSpecs(db *gorm.DB, asset *Asset) error {
	category := uint(0)
	if asset.CategoryID != nil {
		category = *asset.CategoryID
	}

	if category != 1 {
		asset.SpecTransformerID = nil
		asset.SpecTransformer = nil
	}
	if category != 2 {
		asset.SpecElectricalPanelID = nil
		asset.SpecElectricalPanel = nil
	}
	if category != 3 {
		asset.SpecGeneratorID = nil
		asset.SpecGenerator = nil
	}
	if !isPumpCategory(category) {
		asset.SpecPumpID = nil
		asset.SpecPump = nil
	}
	if category != 9 {
		asset.SpecPaddleWheelID = nil
		asset.SpecPaddleWheel = nil
	}
	if category != 13 && category != 14 {
		asset.SpecFireAlarmID = nil
		asset.SpecFireAlarm = nil
	}

	switch {
	case category == 1:
		return saveSpecTransformer(db, asset)
	case category == 2:
		return saveSpecElectricalPanel(db, asset)
	case category == 3:
		return saveSpecGenerator(db, asset)
	case isPumpCategory(category):
		return saveSpecPump(db, asset)
	case category == 9:
		return saveSpecPaddleWheel(db, asset)
	case category == 13, category == 14:
		return saveSpecFireAlarm(db, asset)
	}
	return nil
}

func saveSpecTransformer(db *gorm.DB, asset *Asset) error {
	if asset.SpecTransformer == nil {
		return nil // spec not sent; keep the existing link untouched
	}
	spec := asset.SpecTransformer
	if spec.ID == 0 && asset.SpecTransformerID != nil {
		spec.ID = *asset.SpecTransformerID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecTransformerID = &spec.ID
	return nil
}

func saveSpecElectricalPanel(db *gorm.DB, asset *Asset) error {
	if asset.SpecElectricalPanel == nil {
		return nil
	}
	spec := asset.SpecElectricalPanel
	if spec.ID == 0 && asset.SpecElectricalPanelID != nil {
		spec.ID = *asset.SpecElectricalPanelID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecElectricalPanelID = &spec.ID
	return nil
}

func saveSpecGenerator(db *gorm.DB, asset *Asset) error {
	if asset.SpecGenerator == nil {
		return nil
	}
	spec := asset.SpecGenerator
	if spec.ID == 0 && asset.SpecGeneratorID != nil {
		spec.ID = *asset.SpecGeneratorID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecGeneratorID = &spec.ID
	return nil
}

func saveSpecPump(db *gorm.DB, asset *Asset) error {
	if asset.SpecPump == nil {
		return nil
	}
	spec := asset.SpecPump
	if spec.ID == 0 && asset.SpecPumpID != nil {
		spec.ID = *asset.SpecPumpID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecPumpID = &spec.ID
	return nil
}

func saveSpecFireAlarm(db *gorm.DB, asset *Asset) error {
	if asset.SpecFireAlarm == nil {
		return nil
	}
	spec := asset.SpecFireAlarm
	if spec.ID == 0 && asset.SpecFireAlarmID != nil {
		spec.ID = *asset.SpecFireAlarmID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecFireAlarmID = &spec.ID
	return nil
}

func saveSpecPaddleWheel(db *gorm.DB, asset *Asset) error {
	if asset.SpecPaddleWheel == nil {
		return nil
	}
	spec := asset.SpecPaddleWheel
	if spec.ID == 0 && asset.SpecPaddleWheelID != nil {
		spec.ID = *asset.SpecPaddleWheelID
	}
	var err error
	if spec.ID > 0 {
		err = db.Save(spec).Error
	} else {
		err = db.Create(spec).Error
	}
	if err != nil {
		return err
	}
	asset.SpecPaddleWheelID = &spec.ID
	return nil
}

type specIDSnapshot struct {
	transformer     uint64
	electricalPanel uint64
	generator       uint64
	fireAlarm       uint64
	pump            uint64
	paddleWheel     uint64
}

func snapshotSpecIDs(asset *Asset) specIDSnapshot {
	value := func(id *uint64) uint64 {
		if id == nil {
			return 0
		}
		return *id
	}
	return specIDSnapshot{
		transformer:     value(asset.SpecTransformerID),
		electricalPanel: value(asset.SpecElectricalPanelID),
		generator:       value(asset.SpecGeneratorID),
		fireAlarm:       value(asset.SpecFireAlarmID),
		pump:            value(asset.SpecPumpID),
		paddleWheel:     value(asset.SpecPaddleWheelID),
	}
}

// deleteOrphanedSpecs removes spec records the asset no longer references,
// e.g. the previous category's spec after the category changed.
func deleteOrphanedSpecs(db *gorm.DB, previous specIDSnapshot, asset *Asset) error {
	current := snapshotSpecIDs(asset)
	orphans := []struct {
		previousID uint64
		currentID  uint64
		model      interface{}
	}{
		{previous.transformer, current.transformer, &SpecTransformer{}},
		{previous.electricalPanel, current.electricalPanel, &SpecElectricalPanel{}},
		{previous.generator, current.generator, &SpecGenerator{}},
		{previous.fireAlarm, current.fireAlarm, &SpecFireAlarm{}},
		{previous.pump, current.pump, &SpecPump{}},
		{previous.paddleWheel, current.paddleWheel, &SpecPaddleWheel{}},
	}
	for _, orphan := range orphans {
		if orphan.previousID == 0 || orphan.previousID == orphan.currentID {
			continue
		}
		if err := db.Delete(orphan.model, "id = ?", orphan.previousID).Error; err != nil {
			return err
		}
	}
	return nil
}

func getBuildings(db *gorm.DB, ids []uint) ([]Building, error) {
	if len(ids) == 0 {
		return []Building{}, nil
	}

	var buildings []Building
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Find(&buildings).Error; err != nil {
		return nil, err
	}
	if len(buildings) != len(ids) {
		return nil, gorm.ErrRecordNotFound
	}

	return buildings, nil
}

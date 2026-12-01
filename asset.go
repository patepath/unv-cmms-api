package main

import (
	"errors"
	"log"
	"math"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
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
		c.JSON(404, gin.H{"error": "Asset not found"})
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

	buildings, err := h.getBuildings(asset.BuildingIDs)
	if err != nil {
		c.JSON(400, gin.H{"error": "One or more buildings were not found"})
		return
	}

	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Buildings").Create(&asset).Error; err != nil {
			return err
		}
		return tx.Model(&asset).Association("Buildings").Replace(buildings)
	}); err != nil {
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

	if err := c.ShouldBindJSON(&asset); err != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	if !validGPSCoordinates(asset.Latitude, asset.Longitude) {
		c.JSON(400, gin.H{"error": "Invalid GPS coordinates"})
		return
	}

	var buildings []Building
	if asset.BuildingIDs != nil {
		var err error
		buildings, err = h.getBuildings(asset.BuildingIDs)
		if err != nil {
			c.JSON(400, gin.H{"error": "One or more buildings were not found"})
			return
		}
	}

	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Buildings").Save(&asset).Error; err != nil {
			return err
		}
		if asset.BuildingIDs != nil {
			return tx.Model(&asset).Association("Buildings").Replace(buildings)
		}
		return nil
	}); err != nil {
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

func (h *AssetHandler) getBuildings(ids []uint) ([]Building, error) {
	if len(ids) == 0 {
		return []Building{}, nil
	}

	var buildings []Building
	if err := h.DB.Where("id IN ?", ids).Find(&buildings).Error; err != nil {
		return nil, err
	}
	if len(buildings) != len(ids) {
		return nil, gorm.ErrRecordNotFound
	}

	return buildings, nil
}

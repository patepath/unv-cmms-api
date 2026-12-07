package main

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BuildingHandler struct {
	DB *gorm.DB
}

func (h *BuildingHandler) GetBuildings(c *gin.Context) {
	var buildings []Building
	if err := h.DB.Order("code").Find(&buildings).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, buildings)
}

func (h *BuildingHandler) GetBuilding(c *gin.Context) {
	buildingCode := c.Param("building_code")
	var building Building
	if err := h.DB.Where("code = ?", buildingCode).First(&building).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "Building not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, building)
}

func (h *BuildingHandler) GetBuildingByID(c *gin.Context) {
	id, ok := parseBuildingID(c)
	if !ok {
		return
	}
	var building Building
	if err := h.DB.First(&building, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "Building not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, building)
}

func (h *BuildingHandler) CreateBuilding(c *gin.Context) {
	var building Building
	if err := c.ShouldBindJSON(&building); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.DB.Create(&building).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, building)
}

func (h *BuildingHandler) UpdateBuilding(c *gin.Context) {
	buildingCode := c.Param("building_code")
	h.updateBuilding(c, func(tx *gorm.DB) *gorm.DB {
		return tx.Where("code = ?", buildingCode)
	})
}

func (h *BuildingHandler) UpdateBuildingByID(c *gin.Context) {
	id, ok := parseBuildingID(c)
	if !ok {
		return
	}
	h.updateBuilding(c, func(tx *gorm.DB) *gorm.DB {
		return tx.Where("id = ?", id)
	})
}

func (h *BuildingHandler) updateBuilding(c *gin.Context, lookup func(*gorm.DB) *gorm.DB) {
	var building Building
	var bindErr error
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := lookup(tx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&building).Error; err != nil {
			return err
		}
		id := building.ID
		if bindErr = c.ShouldBindJSON(&building); bindErr != nil {
			return bindErr
		}
		building.ID = id
		return tx.Save(&building).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Building not found"})
		return
	}
	if bindErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": bindErr.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, building)
}

func (h *BuildingHandler) DeleteBuilding(c *gin.Context) {
	id, ok := parseBuildingID(c)
	if !ok {
		return
	}
	result := h.DB.Delete(&Building{}, id)
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": result.Error.Error()})
		return
	}
	if result.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Building not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Building deleted successfully"})
}

func parseBuildingID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid building ID"})
		return 0, false
	}
	return id, true
}

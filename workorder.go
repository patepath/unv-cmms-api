package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WorkOrderHandler struct {
	DB *gorm.DB
}

type workOrderTechnician struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	FullName string `json:"fullName"`
	IsActive bool   `json:"isActive"`
}

func (h *WorkOrderHandler) GetTechnicians(c *gin.Context) {
	if _, ok := authenticatedUser(c, h.DB); !ok {
		return
	}
	technicians := make([]workOrderTechnician, 0)
	if err := h.DB.Model(&User{}).
		Select("id", "username", "full_name", "is_active").
		Where("role = ?", "Technician").
		Order("full_name").Order("username").Find(&technicians).Error; err != nil {
		log.Printf("work order technician lookup failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถโหลดรายชื่อช่างเทคนิคได้"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, technicians)
}

func migrateWorkOrderAssets(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&DataMigration{
			Name: "work_order_asset_id",
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Exec(`UPDATE work_orders
			SET asset_id = (SELECT MIN(assets.id) FROM assets
				WHERE BINARY assets.equipment_code = BINARY work_orders.asset AND assets.deleted_at IS NULL)
			WHERE asset_id IS NULL AND asset IS NOT NULL AND asset <> ''
			AND (SELECT COUNT(*) FROM assets
				WHERE BINARY assets.equipment_code = BINARY work_orders.asset AND assets.deleted_at IS NULL) = 1`).Error; err != nil {
			return err
		}
		var unmatched int64
		if err := tx.Model(&WorkOrder{}).
			Where("asset_id IS NULL AND asset IS NOT NULL AND asset <> ''").
			Count(&unmatched).Error; err != nil {
			return err
		}
		if unmatched > 0 {
			log.Printf("work order asset migration: %d legacy values could not be matched uniquely; retained in asset column", unmatched)
		}
		return nil
	})
}

func beginEditableWorkOrder(c *gin.Context, db *gorm.DB, id interface{}) (*gorm.DB, WorkOrder, bool) {
	var order WorkOrder
	tx := db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return nil, order, false
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, id).Error; err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Work order not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return nil, order, false
	}
	if order.Status == "Completed" {
		tx.Rollback()
		c.JSON(http.StatusConflict, gin.H{"error": "ไม่สามารถแก้ไขใบสั่งงานที่ปิดแล้วได้"})
		return nil, order, false
	}
	return tx, order, true
}

func (h *WorkOrderHandler) GetWorkOrders(c *gin.Context) {
	var workOrders []WorkOrder
	if err := h.DB.Order("scheduled_date, time").Find(&workOrders).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, workOrders)
}

func (h *WorkOrderHandler) GetWorkOrder(c *gin.Context) {
	var workOrder WorkOrder
	if err := h.DB.First(&workOrder, "id = ?", c.Param("id")).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Work order not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, workOrder)
}

func validateWorkOrderAsset(c *gin.Context, db *gorm.DB, assetID *uint64) bool {
	if assetID == nil {
		return true
	}
	if *assetID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "assetId does not identify an existing asset"})
		return false
	}
	var asset Asset
	if err := db.First(&asset, *assetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "assetId does not identify an existing asset"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return false
	}
	return true
}

func (h *WorkOrderHandler) CreateWorkOrder(c *gin.Context) {
	var workOrder WorkOrder
	if err := c.ShouldBindJSON(&workOrder); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if workOrder.Title == "" || workOrder.ScheduledDate == "" || workOrder.Time == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "title, scheduledDate and time are required"})
		return
	}
	if workOrder.Status == "Completed" && !requireAdministrator(c, h.DB) {
		return
	}
	if !validateWorkOrderAsset(c, h.DB, workOrder.AssetID) {
		return
	}
	if !validGPSCoordinates(workOrder.Latitude, workOrder.Longitude) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
		return
	}
	distance, err := workDistanceMeters(h.DB, workOrder.AssetID, workOrder.Latitude, workOrder.Longitude)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถคำนวณระยะจากเครื่องจักรได้"})
		return
	}
	workOrder.DistanceMeters = distance
	if workOrder.Status == "Completed" {
		now := time.Now()
		workOrder.CompletedAt = &now
	} else {
		workOrder.CompletedAt = nil
	}
	if err := h.DB.Create(&workOrder).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, workOrder)
}

func (h *WorkOrderHandler) UpdateWorkOrder(c *gin.Context) {
	tx, workOrder, ok := beginEditableWorkOrder(c, h.DB, c.Param("id"))
	if !ok {
		return
	}
	defer tx.Rollback()

	var input struct {
		AssetID       json.RawMessage `json:"assetId"`
		Title         *string         `json:"title"`
		Priority      *string         `json:"priority"`
		Assignee      *string         `json:"assignee"`
		Status        *string         `json:"status"`
		ScheduledDate *string         `json:"scheduledDate"`
		Time          *string         `json:"time"`
		Details       *string         `json:"details"`
		WorkLog       *string         `json:"workLog"`
		Latitude      json.RawMessage `json:"latitude"`
		Longitude     json.RawMessage `json:"longitude"`
		Distance      json.RawMessage `json:"distanceMeters"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if input.Distance != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Distance is calculated from GPS coordinates"})
		return
	}
	if input.Status != nil && *input.Status == "Completed" && !requireAdministrator(c, tx) {
		return
	}
	updates := map[string]any{}
	assetID := workOrder.AssetID
	if input.AssetID != nil {
		assetID = nil
		if err := json.Unmarshal(input.AssetID, &assetID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "assetId must be a positive integer or null"})
			return
		}
		if !validateWorkOrderAsset(c, tx, assetID) {
			return
		}
		updates["asset_id"] = assetID
		if input.Latitude == nil &&
			((assetID == nil) != (workOrder.AssetID == nil) ||
				assetID != nil && workOrder.AssetID != nil && *assetID != *workOrder.AssetID) {
			updates["distance_meters"] = nil
		}
	}
	if (input.Latitude == nil) != (input.Longitude == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
		return
	}
	if input.Latitude != nil {
		var latitude, longitude *float64
		if err := json.Unmarshal(input.Latitude, &latitude); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
			return
		}
		if err := json.Unmarshal(input.Longitude, &longitude); err != nil || !validGPSCoordinates(latitude, longitude) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
			return
		}
		distance, err := workDistanceMeters(tx, assetID, latitude, longitude)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถคำนวณระยะจากเครื่องจักรได้"})
			return
		}
		updates["latitude"], updates["longitude"], updates["distance_meters"] = latitude, longitude, distance
	}
	if input.Title != nil {
		updates["title"] = *input.Title
	}
	if input.Priority != nil {
		updates["priority"] = *input.Priority
	}
	if input.Assignee != nil {
		updates["assignee"] = *input.Assignee
	}
	if input.Status != nil {
		updates["status"] = *input.Status
		if *input.Status == "Completed" {
			updates["completed_at"] = time.Now()
		}
	}
	if input.ScheduledDate != nil {
		updates["scheduled_date"] = *input.ScheduledDate
	}
	if input.Time != nil {
		updates["time"] = *input.Time
	}
	if input.Details != nil {
		updates["details"] = *input.Details
	}
	if input.WorkLog != nil {
		updates["work_log"] = *input.WorkLog
	}
	if err := tx.Model(&workOrder).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.First(&workOrder, workOrder.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, workOrder)
}

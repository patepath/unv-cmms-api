package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ServiceRecordHandler struct {
	DB *gorm.DB
}

// Lock the record while modifying it or its attachments so closing a job and
// another modification cannot both proceed based on an outdated status.
func beginEditableServiceRecord(c *gin.Context, db *gorm.DB, id interface{}) (*gorm.DB, ServiceRecord, bool) {
	var record ServiceRecord
	tx := db.Begin()
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": tx.Error.Error()})
		return nil, record, false
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&record, id).Error; err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Service record not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return nil, record, false
	}
	if record.IsCompleted {
		tx.Rollback()
		c.JSON(http.StatusConflict, gin.H{"error": "ไม่สามารถแก้ไขงานที่ปิดแล้วได้"})
		return nil, record, false
	}
	return tx, record, true
}

type repeatedServiceRecordRequest struct {
	AssetID        uint      `json:"assetId"`
	RecordType     string    `json:"recordType"`
	ServiceDate    time.Time `json:"serviceDate"`
	Details        string    `json:"details"`
	RepeatInterval string    `json:"repeatInterval"`
	RepeatEndDate  time.Time `json:"repeatEndDate"`
}

const maxRepeatedServiceRecords = 366

func (h *ServiceRecordHandler) GetServiceRecords(c *gin.Context) {
	var serviceRecords []ServiceRecord
	query := h.DB.Order("service_date")
	if recordType := c.Query("type"); recordType != "" {
		query = query.Where("record_type = ?", recordType)
	}
	if err := query.Find(&serviceRecords).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, serviceRecords)
}

func (h *ServiceRecordHandler) GetServiceRecordsByAssetID(c *gin.Context) {
	var serviceRecords []ServiceRecord
	assetID := c.Param("assetId")
	query := h.DB.Where("asset_id = ?", assetID).Order("service_date")
	if recordType := c.Query("type"); recordType != "" {
		query = query.Where("record_type = ?", recordType)
	}
	if err := query.Find(&serviceRecords).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, serviceRecords)
}

func (h *ServiceRecordHandler) GetServiceRecord(c *gin.Context) {
	var serviceRecord ServiceRecord
	id := c.Param("id")

	if err := h.DB.First(&serviceRecord, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Service record not found"})
		return
	}

	c.JSON(http.StatusOK, serviceRecord)
}
func (h *ServiceRecordHandler) CreateServiceRecord(c *gin.Context) {
	var serviceRecord ServiceRecord
	if err := c.ShouldBindJSON(&serviceRecord); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if serviceRecord.AssetID == 0 || serviceRecord.ServiceDate.IsZero() || serviceRecord.Details == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "assetId, serviceDate and details are required"})
		return
	}
	if serviceRecord.RecordType == "" {
		serviceRecord.RecordType = "OM"
	}
	if serviceRecord.EndDate != nil && !serviceRecord.EndDate.After(serviceRecord.ServiceDate) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "endDate must be after serviceDate"})
		return
	}
	if !validGPSCoordinates(serviceRecord.Latitude, serviceRecord.Longitude) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
		return
	}
	assetID := uint64(serviceRecord.AssetID)
	distance, err := workDistanceMeters(h.DB, &assetID, serviceRecord.Latitude, serviceRecord.Longitude)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถคำนวณระยะจากเครื่องจักรได้"})
		return
	}
	serviceRecord.DistanceMeters = distance

	if serviceRecord.IsCompleted {
		if !requireAdministrator(c, h.DB) {
			return
		}
		now := time.Now()
		serviceRecord.CompletedAt = &now
	}
	if err := h.DB.Create(&serviceRecord).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, serviceRecord)
}

func (h *ServiceRecordHandler) CreateRepeatedServiceRecords(c *gin.Context) {
	var request repeatedServiceRecordRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if request.AssetID == 0 || request.ServiceDate.IsZero() || request.Details == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "assetId, serviceDate and details are required"})
		return
	}
	if request.RecordType != "PM" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Repeated service records support PM only"})
		return
	}
	if request.RepeatEndDate.IsZero() || request.ServiceDate.After(request.RepeatEndDate) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "repeatEndDate must be on or after serviceDate"})
		return
	}

	records := make([]ServiceRecord, 0)
	for index := 0; ; index++ {
		serviceDate, ok := repeatServiceDate(request.ServiceDate, request.RepeatInterval, index)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid repeat interval"})
			return
		}
		if serviceDate.After(request.RepeatEndDate) {
			break
		}
		if len(records) == maxRepeatedServiceRecords {
			c.JSON(http.StatusBadRequest, gin.H{"error": "repeat range must not exceed 366 records"})
			return
		}
		records = append(records, ServiceRecord{
			AssetID:     request.AssetID,
			RecordType:  request.RecordType,
			ServiceDate: serviceDate,
			Details:     request.Details,
		})
	}

	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		return tx.Create(&records).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, records)
}

func repeatServiceDate(start time.Time, interval string, occurrence int) (time.Time, bool) {
	switch interval {
	case "daily":
		return start.AddDate(0, 0, occurrence), true
	case "weekly":
		return start.AddDate(0, 0, occurrence*7), true
	case "every15days":
		return start.AddDate(0, 0, occurrence*15), true
	case "monthly":
		return start.AddDate(0, occurrence, 0), true
	case "quarterly":
		return start.AddDate(0, occurrence*3, 0), true
	case "halfYearly":
		return start.AddDate(0, occurrence*6, 0), true
	case "yearly":
		return start.AddDate(occurrence, 0, 0), true
	default:
		return time.Time{}, false
	}
}

func (h *ServiceRecordHandler) UpdateServiceRecord(c *gin.Context) {
	id := c.Param("id")
	tx, serviceRecord, ok := beginEditableServiceRecord(c, h.DB, id)
	if !ok {
		return
	}
	defer tx.Rollback()

	recordID := serviceRecord.ID
	originalAssetID := serviceRecord.AssetID
	originalDistance := serviceRecord.DistanceMeters
	if err := c.ShouldBindBodyWith(&serviceRecord, binding.JSON); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var gpsInput struct {
		Latitude  json.RawMessage `json:"latitude"`
		Longitude json.RawMessage `json:"longitude"`
		Distance  json.RawMessage `json:"distanceMeters"`
	}
	if err := c.ShouldBindBodyWith(&gpsInput, binding.JSON); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if serviceRecord.ID != recordID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Service record ID cannot be changed"})
		return
	}
	if gpsInput.Distance != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Distance is calculated from GPS coordinates"})
		return
	}
	if (gpsInput.Latitude == nil) != (gpsInput.Longitude == nil) ||
		!validGPSCoordinates(serviceRecord.Latitude, serviceRecord.Longitude) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid GPS coordinates"})
		return
	}
	serviceRecord.DistanceMeters = originalDistance
	if gpsInput.Latitude != nil {
		assetID := uint64(serviceRecord.AssetID)
		distance, err := workDistanceMeters(tx, &assetID, serviceRecord.Latitude, serviceRecord.Longitude)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "ไม่สามารถคำนวณระยะจากเครื่องจักรได้"})
			return
		}
		serviceRecord.DistanceMeters = distance
	} else if serviceRecord.AssetID != originalAssetID {
		serviceRecord.DistanceMeters = nil
	}
	if serviceRecord.IsCompleted {
		if !requireAdministrator(c, tx) {
			return
		}
		now := time.Now()
		serviceRecord.CompletedAt = &now
	}

	if err := tx.Save(&serviceRecord).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, serviceRecord)
}

func (h *ServiceRecordHandler) DeleteServiceRecord(c *gin.Context) {
	id := c.Param("id")
	tx, serviceRecord, ok := beginEditableServiceRecord(c, h.DB, id)
	if !ok {
		return
	}
	defer tx.Rollback()

	if err := tx.Delete(&serviceRecord).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Service record deleted successfully"})
}

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ServiceRecordHandler struct {
	DB *gorm.DB
}

type PMChecklist struct {
	FormCode string            `json:"formCode"`
	FormName string            `json:"formName"`
	Items    []PMChecklistItem `json:"items"`
}

type PMChecklistItem struct {
	ID            string `json:"id"`
	Group         string `json:"group"`
	Title         string `json:"title"`
	Criteria      string `json:"criteria"`
	Status        string `json:"status"`
	MeasuredValue string `json:"measuredValue"`
	Remarks       string `json:"remarks"`
}

func validPMChecklist(record ServiceRecord) bool {
	checklist := record.PMChecklist
	if checklist == nil {
		return true
	}
	if record.RecordType != "PM" || !strings.HasPrefix(checklist.FormCode, "FO-BGM-MAN-") ||
		checklist.FormCode == "FO-BGM-MAN-08" || len(checklist.FormCode) != len("FO-BGM-MAN-05") ||
		utf8.RuneCountInString(checklist.FormName) > 255 || strings.TrimSpace(checklist.FormName) == "" ||
		len(checklist.Items) == 0 || len(checklist.Items) > 100 {
		return false
	}
	validCodes := map[string]bool{
		"05": true, "06": true, "07": true, "09": true, "10": true, "11": true, "12": true,
		"13": true, "14": true, "15": true, "16": true, "17": true, "18": true,
	}
	if !validCodes[checklist.FormCode[len(checklist.FormCode)-2:]] {
		return false
	}
	seen := make(map[string]bool)
	for _, item := range checklist.Items {
		if strings.TrimSpace(item.ID) == "" || utf8.RuneCountInString(item.ID) > 20 || seen[item.ID] ||
			strings.TrimSpace(item.Title) == "" || utf8.RuneCountInString(item.Title) > 1000 ||
			utf8.RuneCountInString(item.Group) > 1000 || utf8.RuneCountInString(item.Criteria) > 2000 ||
			utf8.RuneCountInString(item.MeasuredValue) > 1000 || utf8.RuneCountInString(item.Remarks) > 1000 {
			return false
		}
		switch item.Status {
		case "", "normal", "abnormal", "not_applicable":
		default:
			return false
		}
		seen[item.ID] = true
	}
	return true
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
	if !validPMChecklist(serviceRecord) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ข้อมูลรายการตรวจ PM ไม่ถูกต้อง"})
		return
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
	if !validPMChecklist(serviceRecord) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ข้อมูลรายการตรวจ PM ไม่ถูกต้อง"})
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

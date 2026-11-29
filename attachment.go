package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type AttachmentHandler struct {
	DB *gorm.DB
}

func uploadDirectory(uploadedAt time.Time) string {
	return filepath.Join("uploads", uploadedAt.Format("2006"))
}

func (h *AttachmentHandler) UploadAttachment(c *gin.Context) {
	serviceRecordID := c.Param("serviceRecordId")

	tx, _, ok := beginEditableServiceRecord(c, h.DB, serviceRecordID)
	if !ok {
		return
	}
	defer tx.Rollback()

	// Get uploaded file
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to get file from request"})
		return
	}

	// Validate file size (max 50MB)
	if file.Size > 50*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "File size exceeds maximum limit of 50MB"})
		return
	}

	uploadedAt := time.Now()
	uploadsDir := uploadDirectory(uploadedAt)
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create uploads directory"})
		return
	}

	// Generate unique filename with timestamp
	filename := fmt.Sprintf("sr_%s_%d_%s", serviceRecordID, time.Now().Unix(), file.Filename)
	filepath := filepath.Join(uploadsDir, filename)
	saved := false
	created := false
	defer func() {
		if created && !saved {
			if err := os.Remove(filepath); err != nil && !os.IsNotExist(err) {
				fmt.Printf("Warning: Failed to remove file %s: %v\n", filepath, err)
			}
		}
	}()

	// Save file
	src, err := file.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to open uploaded file"})
		return
	}
	defer src.Close()

	dst, err := os.Create(filepath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save file"})
		return
	}
	created = true
	defer dst.Close()

	if _, err = io.Copy(dst, src); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to copy file"})
		return
	}

	// Save attachment record to database
	attachment := Attachment{
		ServiceRecordID: parseUint(serviceRecordID),
		FileName:        file.Filename,
		FilePath:        filepath,
		FileSize:        file.Size,
		FileType:        file.Header.Get("Content-Type"),
	}

	if err := tx.Create(&attachment).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	saved = true

	c.JSON(http.StatusCreated, attachment)
}

func (h *AttachmentHandler) GetAttachments(c *gin.Context) {
	serviceRecordID := c.Param("serviceRecordId")

	var attachments []Attachment
	if err := h.DB.Where("service_record_id = ?", serviceRecordID).Find(&attachments).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, attachments)
}

func (h *AttachmentHandler) DeleteAttachment(c *gin.Context) {
	id := c.Param("id")

	var attachment Attachment
	if err := h.DB.First(&attachment, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Attachment not found"})
		return
	}

	tx, _, ok := beginEditableServiceRecord(c, h.DB, attachment.ServiceRecordID)
	if !ok {
		return
	}
	defer tx.Rollback()

	result := tx.Delete(&attachment)
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": result.Error.Error()})
		return
	}
	if result.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Attachment not found"})
		return
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if err := os.Remove(attachment.FilePath); err != nil {
		fmt.Printf("Warning: Failed to delete file %s: %v\n", attachment.FilePath, err)
	}

	c.JSON(http.StatusOK, gin.H{"message": "Attachment deleted successfully"})
}

func (h *AttachmentHandler) DownloadAttachment(c *gin.Context) {
	id := c.Param("id")

	var attachment Attachment
	if err := h.DB.First(&attachment, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Attachment not found"})
		return
	}

	c.FileAttachment(attachment.FilePath, attachment.FileName)
}

// Helper function to parse string to uint
func parseUint(s string) uint {
	var id uint
	fmt.Sscanf(s, "%d", &id)
	return id
}

// UploadAttachments handles uploading multiple files
func (h *AttachmentHandler) UploadAttachments(c *gin.Context) {
	serviceRecordID := c.Param("serviceRecordId")

	tx, _, ok := beginEditableServiceRecord(c, h.DB, serviceRecordID)
	if !ok {
		return
	}
	defer tx.Rollback()

	// Get multipart form
	form, err := c.MultipartForm()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse multipart form"})
		return
	}

	files := form.File["files"]
	if len(files) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No files provided"})
		return
	}

	uploadedAttachments := []Attachment{}
	failedFiles := []string{}
	saved := false
	defer func() {
		if !saved {
			for _, attachment := range uploadedAttachments {
				if err := os.Remove(attachment.FilePath); err != nil && !os.IsNotExist(err) {
					fmt.Printf("Warning: Failed to remove file %s: %v\n", attachment.FilePath, err)
				}
			}
		}
	}()

	uploadedAt := time.Now()
	uploadsDir := uploadDirectory(uploadedAt)
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create uploads directory"})
		return
	}

	// Process each file
	for _, file := range files {
		// Validate file size
		if file.Size > 50*1024*1024 {
			failedFiles = append(failedFiles, fmt.Sprintf("%s (exceeds 50MB limit)", file.Filename))
			continue
		}

		// Generate unique filename
		filename := fmt.Sprintf("sr_%s_%d_%s", serviceRecordID, uploadedAt.Unix(), file.Filename)
		filepath := filepath.Join(uploadsDir, filename)

		// Save file
		src, err := file.Open()
		if err != nil {
			failedFiles = append(failedFiles, file.Filename)
			continue
		}

		dst, err := os.Create(filepath)
		if err != nil {
			src.Close()
			failedFiles = append(failedFiles, file.Filename)
			continue
		}

		if _, err = io.Copy(dst, src); err != nil {
			src.Close()
			dst.Close()
			os.Remove(filepath)
			failedFiles = append(failedFiles, file.Filename)
			continue
		}

		src.Close()
		dst.Close()

		// Save attachment record
		attachment := Attachment{
			ServiceRecordID: parseUint(serviceRecordID),
			FileName:        file.Filename,
			FilePath:        filepath,
			FileSize:        file.Size,
			FileType:        file.Header.Get("Content-Type"),
		}

		if err := tx.Create(&attachment).Error; err != nil {
			os.Remove(filepath)
			failedFiles = append(failedFiles, file.Filename)
			continue
		}

		uploadedAttachments = append(uploadedAttachments, attachment)
	}

	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	saved = true
	c.JSON(http.StatusCreated, gin.H{
		"uploaded": uploadedAttachments,
		"failed":   failedFiles,
	})
}

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type WorkOrderAttachmentHandler struct {
	DB *gorm.DB
}

func (h *WorkOrderAttachmentHandler) GetAttachments(c *gin.Context) {
	var attachments []WorkOrderAttachment
	if err := h.DB.Where("work_order_id = ?", c.Param("workOrderId")).Find(&attachments).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, attachments)
}

func removeWorkOrderFile(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("Failed to remove work order attachment %s: %v", path, err)
	}
}

func saveWorkOrderFile(tx *gorm.DB, orderID uint, dir string, file *multipart.FileHeader) (WorkOrderAttachment, error) {
	attachment := WorkOrderAttachment{}
	src, err := file.Open()
	if err != nil {
		return attachment, err
	}
	defer src.Close()
	dst, err := os.CreateTemp(dir, fmt.Sprintf("wo_%d_*_%s", orderID, filepath.Base(file.Filename)))
	if err != nil {
		return attachment, err
	}
	path := dst.Name()
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		removeWorkOrderFile(path)
		return attachment, err
	}
	if err := dst.Close(); err != nil {
		removeWorkOrderFile(path)
		return attachment, err
	}
	attachment = WorkOrderAttachment{
		WorkOrderID: orderID,
		FileName:    file.Filename,
		FilePath:    path,
		FileSize:    file.Size,
		FileType:    file.Header.Get("Content-Type"),
	}
	if err := tx.Create(&attachment).Error; err != nil {
		removeWorkOrderFile(path)
		return WorkOrderAttachment{}, err
	}
	return attachment, nil
}

func (h *WorkOrderAttachmentHandler) UploadAttachments(c *gin.Context) {
	tx, order, ok := beginEditableWorkOrder(c, h.DB, c.Param("workOrderId"))
	if !ok {
		return
	}
	defer tx.Rollback()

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
	dir := uploadDirectory(time.Now())
	if err := os.MkdirAll(dir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create uploads directory"})
		return
	}
	uploaded := []WorkOrderAttachment{}
	failed := []string{}
	committed := false
	defer func() {
		if !committed {
			for _, attachment := range uploaded {
				removeWorkOrderFile(attachment.FilePath)
			}
		}
	}()
	for _, file := range files {
		if file.Size > 50*1024*1024 {
			failed = append(failed, fmt.Sprintf("%s (exceeds 50MB limit)", file.Filename))
			continue
		}
		attachment, err := saveWorkOrderFile(tx, order.ID, dir, file)
		if err != nil {
			log.Printf("Failed to upload work order attachment %q: %v", file.Filename, err)
			failed = append(failed, file.Filename)
			continue
		}
		uploaded = append(uploaded, attachment)
	}
	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	committed = true
	c.JSON(http.StatusCreated, gin.H{"uploaded": uploaded, "failed": failed})
}

func (h *WorkOrderAttachmentHandler) DeleteAttachment(c *gin.Context) {
	var attachment WorkOrderAttachment
	if err := h.DB.First(&attachment, c.Param("id")).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Attachment not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	tx, _, ok := beginEditableWorkOrder(c, h.DB, attachment.WorkOrderID)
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
	removeWorkOrderFile(attachment.FilePath)
	c.JSON(http.StatusOK, gin.H{"message": "Attachment deleted successfully"})
}

func (h *WorkOrderAttachmentHandler) DownloadAttachment(c *gin.Context) {
	var attachment WorkOrderAttachment
	if err := h.DB.First(&attachment, c.Param("id")).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Attachment not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.FileAttachment(attachment.FilePath, attachment.FileName)
}

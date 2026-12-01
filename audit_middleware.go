package main

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func auditMiddleware(audit *auditLog, db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		route := c.FullPath()
		authEvent := ""
		switch {
		case strings.HasSuffix(route, "/auth/login") && c.Request.Method == http.MethodPost:
			authEvent = "authentication.login"
		case strings.HasSuffix(route, "/auth/session") && c.Request.Method == http.MethodDelete:
			authEvent = "authentication.logout"
		case strings.HasSuffix(route, "/auth/me") && c.Request.Method == http.MethodGet:
			authEvent = "authentication.session_check"
		}
		mutation := c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut ||
			c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodDelete

		var actor User
		header := strings.Fields(c.GetHeader("Authorization"))
		if mutation && authEvent == "" && len(header) == 2 &&
			strings.EqualFold(header[0], "Bearer") && len(header[1]) == 43 {
			user, status, _ := lookupAuthenticatedUser(c, db)
			if status == http.StatusInternalServerError {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "ไม่สามารถตรวจสอบผู้ใช้งานสำหรับ audit log ได้"})
				event := requestAuditEvent(c, "authentication.identity_lookup_error", User{})
				writeAuditEvent(audit, "authentication", event)
				return
			}
			if status == 0 {
				actor = user
			}
		}

		c.Next()
		if value, ok := c.Get("auditUser"); ok {
			if user, ok := value.(User); ok {
				actor = user
			}
		}
		if authEvent != "" {
			event := requestAuditEvent(c, authEvent, actor)
			if authEvent == "authentication.login" && actor.ID == 0 {
				if username, ok := c.Get("auditLoginUsername"); ok {
					event.Username, _ = username.(string)
				}
			}
			writeAuditEvent(audit, "authentication", event)
		} else if c.Writer.Status() == http.StatusUnauthorized || c.Writer.Status() == http.StatusForbidden {
			writeAuditEvent(audit, "authentication", requestAuditEvent(c, "authentication.authorization_denied", actor))
		}
		if mutation && authEvent == "" && actor.Role == "Administrator" {
			writeAuditEvent(audit, "admin-audit", requestAuditEvent(c, "admin.mutation", actor))
		}
	}
}

func requestAuditEvent(c *gin.Context, event string, actor User) auditEvent {
	return auditEvent{
		Event: event, UserID: actor.ID, Username: actor.Username, Role: actor.Role,
		Method: c.Request.Method, Route: c.FullPath(), Path: c.Request.URL.EscapedPath(),
		Status: c.Writer.Status(), ClientIP: c.ClientIP(),
	}
}

func writeAuditEvent(audit *auditLog, kind string, event auditEvent) {
	if err := audit.write(kind, event); err != nil {
		log.Printf("CRITICAL: cannot write %s audit event: %v", kind, err)
	}
}

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type recordTestDB struct {
	recordType            string
	completed             bool
	queries               []string
	writes                int
	commits               int
	filePath              string
	insertArgs            []driver.NamedValue
	updateArgs            []driver.NamedValue
	assetUpdateArgs       []driver.NamedValue
	assetInsertArgs       []driver.NamedValue
	assetUpdateQuery      string
	assetLatitude         driver.Value
	assetLongitude        driver.Value
	workOrderMissing      bool
	workOrderError        error
	workOrderArgs         []driver.NamedValue
	workOrderStatus       string
	workOrderUpdateQuery  string
	workOrderUpdateArgs   []driver.NamedValue
	workOrderAssetUpdated bool
	workOrderAssetValue   driver.Value
	workOrderLatitude     driver.Value
	workOrderLongitude    driver.Value
	workOrderDistance     driver.Value
	recordLatitude        driver.Value
	recordLongitude       driver.Value
	recordDistance        driver.Value
	recordChecklist       driver.Value
	assetMissing          bool
	assetError            error
	assetCategoryID       driver.Value
	assetSpecTransformer  driver.Value
	specStatements        []string
	specDeleteArgs        []driver.NamedValue
	authUser              *User
	authSession           *AuthSession
	authSessionError      error
	technician            *User
	technicianError       error
	technicianQueryArgs   []driver.NamedValue
}

type recordTestConnector struct{ db *recordTestDB }
type recordTestDriver struct{ db *recordTestDB }
type recordTestConn struct{ db *recordTestDB }
type recordTestTx struct{ db *recordTestDB }
type recordTestResult struct{}
type recordTestRows struct {
	columns []string
	values  []driver.Value
}

func (c recordTestConnector) Connect(context.Context) (driver.Conn, error) {
	return recordTestConn{c.db}, nil
}
func (c recordTestConnector) Driver() driver.Driver { return recordTestDriver{c.db} }
func (d recordTestDriver) Open(string) (driver.Conn, error) {
	return recordTestConn{d.db}, nil
}
func (c recordTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c recordTestConn) Close() error                        { return nil }
func (c recordTestConn) Begin() (driver.Tx, error)           { return recordTestTx{c.db}, nil }
func (tx recordTestTx) Commit() error                        { tx.db.commits++; return nil }
func (tx recordTestTx) Rollback() error                      { return nil }
func (recordTestResult) LastInsertId() (int64, error)        { return 7, nil }
func (recordTestResult) RowsAffected() (int64, error)        { return 1, nil }
func (r *recordTestRows) Columns() []string                  { return r.columns }
func (r *recordTestRows) Close() error                       { return nil }
func (r *recordTestRows) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}
func (c recordTestConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.db.queries = append(c.db.queries, query)
	if strings.Contains(query, "`auth_sessions`") {
		if c.db.authSessionError != nil {
			return nil, c.db.authSessionError
		}
		rows := &recordTestRows{columns: []string{"token_hash", "user_id", "expires_at"}}
		if c.db.authSession != nil && len(args) >= 2 &&
			args[0].Value == c.db.authSession.TokenHash &&
			c.db.authSession.ExpiresAt.After(args[1].Value.(time.Time)) {
			rows.values = []driver.Value{c.db.authSession.TokenHash, int64(c.db.authSession.UserID), c.db.authSession.ExpiresAt}
		}
		return rows, nil
	}
	if strings.Contains(query, "`users`") {
		if strings.Contains(query, "role = ?") && strings.Contains(query, "full_name") {
			c.db.technicianQueryArgs = append(c.db.technicianQueryArgs, args...)
			if c.db.technicianError != nil {
				return nil, c.db.technicianError
			}
			rows := &recordTestRows{columns: []string{"id", "username", "full_name", "is_active"}}
			if c.db.technician != nil && len(args) > 0 && args[0].Value == "Technician" {
				rows.values = []driver.Value{int64(c.db.technician.ID), c.db.technician.Username,
					c.db.technician.FullName, c.db.technician.IsActive}
			}
			return rows, nil
		}
		rows := &recordTestRows{columns: []string{"id", "username", "full_name", "role", "is_active", "password_hash"}}
		if c.db.authUser != nil && len(args) > 0 &&
			(fmt.Sprint(args[0].Value) == c.db.authUser.Username || fmt.Sprint(args[0].Value) == fmt.Sprint(c.db.authUser.ID) ||
				strings.Contains(query, "role = ?") && c.db.authUser.Role == "Administrator" && c.db.authUser.IsActive) {
			var passwordHash driver.Value
			if c.db.authUser.PasswordHash != nil {
				passwordHash = *c.db.authUser.PasswordHash
			}
			rows.values = []driver.Value{int64(c.db.authUser.ID), c.db.authUser.Username,
				c.db.authUser.FullName, c.db.authUser.Role, c.db.authUser.IsActive, passwordHash}
		}
		return rows, nil
	}
	if strings.Contains(query, "`work_orders`") {
		c.db.workOrderArgs = append(c.db.workOrderArgs, args...)
		if c.db.workOrderError != nil {
			return nil, c.db.workOrderError
		}
		rows := &recordTestRows{columns: []string{"id", "title", "asset_id", "details", "status", "latitude", "longitude", "distance_meters"}}
		if !c.db.workOrderMissing {
			assetID := driver.Value(int64(1))
			if c.db.workOrderAssetUpdated {
				assetID = c.db.workOrderAssetValue
			}
			rows.values = []driver.Value{int64(5), "repair", assetID, "inspect", c.db.workOrderStatus,
				c.db.workOrderLatitude, c.db.workOrderLongitude, c.db.workOrderDistance}
		}
		return rows, nil
	}
	if strings.Contains(query, "`assets`") {
		if c.db.assetError != nil {
			return nil, c.db.assetError
		}
		rows := &recordTestRows{columns: []string{"id", "equipment_code", "location", "latitude", "longitude", "category_id", "spec_transformer_id"}}
		if !c.db.assetMissing {
			rows.values = []driver.Value{int64(5), "A1", "original", c.db.assetLatitude, c.db.assetLongitude, c.db.assetCategoryID, c.db.assetSpecTransformer}
		}
		return rows, nil
	}
	if strings.Contains(query, "`attachments`") {
		return &recordTestRows{
			columns: []string{"id", "service_record_id", "file_path"},
			values:  []driver.Value{int64(7), int64(5), c.db.filePath},
		}, nil
	}
	return &recordTestRows{
		columns: []string{"id", "asset_id", "record_type", "is_completed", "details", "latitude", "longitude", "distance_meters", "om_checklist"},
		values: []driver.Value{int64(5), int64(1), c.db.recordType, c.db.completed, "original",
			c.db.recordLatitude, c.db.recordLongitude, c.db.recordDistance, c.db.recordChecklist},
	}, nil
}
func (c recordTestConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.db.writes++
	if strings.HasPrefix(query, "INSERT INTO `auth_sessions`") {
		c.db.authSession = &AuthSession{
			TokenHash: args[0].Value.(string),
			UserID:    uint(args[1].Value.(int64)),
			ExpiresAt: args[2].Value.(time.Time),
		}
	}
	if strings.HasPrefix(query, "DELETE FROM `auth_sessions`") && c.db.authSession != nil {
		if strings.Contains(query, "token_hash") && args[0].Value == c.db.authSession.TokenHash ||
			strings.Contains(query, "user_id") && args[0].Value == int64(c.db.authSession.UserID) ||
			strings.Contains(query, "expires_at") && !c.db.authSession.ExpiresAt.After(args[0].Value.(time.Time)) {
			c.db.authSession = nil
		}
	}
	if strings.HasPrefix(query, "INSERT INTO `attachments`") {
		c.db.insertArgs = append(c.db.insertArgs, args...)
	}
	if strings.HasPrefix(query, "UPDATE `service_records`") {
		c.db.updateArgs = append(c.db.updateArgs, args...)
		setPart := strings.SplitN(strings.SplitN(query, " SET ", 2)[1], " WHERE ", 2)[0]
		for i, assignment := range strings.Split(setPart, ",") {
			if strings.TrimSpace(assignment) == "`om_checklist`=?" {
				c.db.recordChecklist = args[i].Value
			}
		}
	}
	if strings.HasPrefix(query, "UPDATE `assets`") {
		c.db.assetUpdateArgs = append(c.db.assetUpdateArgs, args...)
		c.db.assetUpdateQuery = query
	}
	if strings.HasPrefix(query, "UPDATE `work_orders`") {
		c.db.workOrderUpdateArgs = append(c.db.workOrderUpdateArgs, args...)
		c.db.workOrderUpdateQuery = query
		if strings.Contains(query, "`asset_id`=?") {
			c.db.workOrderAssetUpdated = true
			c.db.workOrderAssetValue = args[0].Value
		}
		setPart := strings.SplitN(strings.SplitN(query, " SET ", 2)[1], " WHERE ", 2)[0]
		for i, assignment := range strings.Split(setPart, ",") {
			switch strings.TrimSpace(assignment) {
			case "`latitude`=?":
				c.db.workOrderLatitude = args[i].Value
			case "`longitude`=?":
				c.db.workOrderLongitude = args[i].Value
			case "`distance_meters`=?":
				c.db.workOrderDistance = args[i].Value
			}
		}
	}
	if strings.HasPrefix(query, "INSERT INTO `assets`") {
		c.db.assetInsertArgs = append(c.db.assetInsertArgs, args...)
	}
	if strings.HasPrefix(query, "INSERT INTO `spec_") || strings.HasPrefix(query, "UPDATE `spec_") {
		c.db.specStatements = append(c.db.specStatements, query)
	}
	if strings.HasPrefix(query, "DELETE FROM `spec_") {
		c.db.specStatements = append(c.db.specStatements, query)
		c.db.specDeleteArgs = append(c.db.specDeleteArgs, args...)
	}
	return recordTestResult{}, nil
}

func TestServiceRecordGPS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		body       string
		recordType string
		completed  bool
		wantStatus int
	}{
		{"OM coordinates", `{"latitude":13.123456,"longitude":100.654321}`, "OM", false, 200},
		{"PM zero coordinates", `{"latitude":0,"longitude":0}`, "PM", false, 200},
		{"missing longitude", `{"latitude":13}`, "PM", false, 400},
		{"invalid latitude", `{"latitude":91,"longitude":100}`, "OM", false, 400},
		{"invalid longitude", `{"latitude":13,"longitude":-181}`, "OM", false, 400},
		{"completed job", `{"latitude":13,"longitude":100}`, "PM", true, 409},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &recordTestDB{recordType: tt.recordType, completed: tt.completed}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			router.PUT("/serviceRecord/:id", (&ServiceRecordHandler{DB: db}).UpdateServiceRecord)
			request := httptest.NewRequest("PUT", "/serviceRecord/5", strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tt.wantStatus != 200 {
				if state.writes != 0 || state.commits != 0 {
					t.Fatalf("unexpected write or commit: %+v", state)
				}
				return
			}
			if state.writes != 1 || state.commits != 1 {
				t.Fatalf("coordinates were not saved: %+v", state)
			}
			if !strings.Contains(response.Body.String(), `"latitude":`) ||
				!strings.Contains(response.Body.String(), `"longitude":`) {
				t.Fatalf("coordinates missing from response: %s", response.Body.String())
			}
			var latitude, longitude float64
			if tt.recordType == "OM" {
				latitude, longitude = 13.123456, 100.654321
			}
			foundLat, foundLon := false, false
			for _, arg := range state.updateArgs {
				foundLat = foundLat || arg.Value == latitude
				foundLon = foundLon || arg.Value == longitude
			}
			if !foundLat || !foundLon {
				t.Fatalf("coordinates missing from database update: %+v", state.updateArgs)
			}
		})
	}
}

func TestCompletedOMRejectsChanges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		recordType string
		completed  bool
		wantStatus int
		wantWrites int
		wantCommit int
	}{
		{"update completed OM", "PUT", "/serviceRecord/5", `{"workLog":"changed"}`, "OM", true, 409, 0, 0},
		{"reopen completed OM", "PUT", "/serviceRecord/5", `{"isCompleted":false}`, "OM", true, 409, 0, 0},
		{"delete completed OM", "DELETE", "/serviceRecord/5", "", "OM", true, 409, 0, 0},
		{"upload one to completed OM", "POST", "/attachment/5", "", "OM", true, 409, 0, 0},
		{"upload multiple to completed OM", "POST", "/attachment/5/multiple", "", "OM", true, 409, 0, 0},
		{"delete completed OM attachment", "DELETE", "/attachment/7", "", "OM", true, 409, 0, 0},
		{"update open OM", "PUT", "/serviceRecord/5", `{"workLog":"changed"}`, "OM", false, 200, 1, 1},
		{"delete open OM attachment", "DELETE", "/attachment/7", "", "OM", false, 200, 1, 1},
		{"upload one to open OM", "POST", "/attachment/5", "", "OM", false, 400, 0, 0},
		{"upload multiple to open OM", "POST", "/attachment/5/multiple", "", "OM", false, 400, 0, 0},
		{"change record ID", "PUT", "/serviceRecord/5", `{"id":9}`, "OM", false, 400, 0, 0},
		{"update completed PM", "PUT", "/serviceRecord/5", `{"workLog":"changed"}`, "PM", true, 409, 0, 0},
		{"upload to completed PM", "POST", "/attachment/5/multiple", "", "PM", true, 409, 0, 0},
		{"delete completed PM attachment", "DELETE", "/attachment/7", "", "PM", true, 409, 0, 0},
		{"update open PM", "PUT", "/serviceRecord/5", `{"workLog":"changed"}`, "PM", false, 200, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "attachment")
			if err := os.WriteFile(filePath, []byte("attachment"), 0600); err != nil {
				t.Fatal(err)
			}
			state := &recordTestDB{recordType: tt.recordType, completed: tt.completed, filePath: filePath}
			conn := sql.OpenDB(recordTestConnector{state})
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
				DisableAutomaticPing: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			records := &ServiceRecordHandler{DB: db}
			attachments := &AttachmentHandler{DB: db}
			router := gin.New()
			router.PUT("/serviceRecord/:id", records.UpdateServiceRecord)
			router.DELETE("/serviceRecord/:id", records.DeleteServiceRecord)
			router.POST("/attachment/:serviceRecordId", attachments.UploadAttachment)
			router.POST("/attachment/:serviceRecordId/multiple", attachments.UploadAttachments)
			router.DELETE("/attachment/:id", attachments.DeleteAttachment)
			request := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.wantStatus || state.writes != tt.wantWrites || state.commits != tt.wantCommit {
				t.Fatalf("status=%d writes=%d commits=%d response=%s", response.Code, state.writes, state.commits, response.Body.String())
			}
			if tt.path == "/attachment/7" {
				_, err := os.Stat(filePath)
				if (tt.completed && err != nil) || (!tt.completed && !os.IsNotExist(err)) {
					t.Fatalf("unexpected attachment file state: %v", err)
				}
			}
			locked := false
			for _, query := range state.queries {
				if strings.Contains(query, "`service_records`") && strings.Contains(query, "FOR UPDATE") {
					locked = true
				}
			}
			if !locked {
				t.Fatalf("service record was not locked: %v", state.queries)
			}
		})
	}
}

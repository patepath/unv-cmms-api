package main

import (
	"database/sql"
	"os"
	"testing"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestMaintenanceMigrationMySQL(t *testing.T) {
	dsn := os.Getenv("CMMS_MAINTENANCE_MIGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set CMMS_MAINTENANCE_MIGRATION_TEST_DSN to an empty dedicated database")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.DBName != "cmms_maintenance_migration_test" {
		t.Fatal("integration test requires the dedicated cmms_maintenance_migration_test database")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if db.Migrator().HasTable("service_records") || db.Migrator().HasTable("data_migrations") {
		t.Fatal("test database must not contain service record or migration tables")
	}
	if err := db.Exec(`CREATE TABLE service_records (
		id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, asset_id BIGINT UNSIGNED NOT NULL,
		record_type VARCHAR(10) NOT NULL, pm_checklist LONGTEXT, deleted_at DATETIME(3)
	) ENGINE=InnoDB`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&ServiceRecord{}, &DataMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO service_records (asset_id, record_type, pm_checklist, om_checklist, deleted_at)
		VALUES (1, 'PM', 'old checklist', 'conflict', NULL), (2, 'OM', NULL, NULL, NULL),
		(3, 'PM', 'deleted checklist', NULL, '2026-01-01')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateMaintenanceTypes(db); err == nil {
		t.Fatal("expected conflicting checklists to fail migration")
	}
	var applied int64
	if err := db.Model(&DataMigration{}).Count(&applied).Error; err != nil || applied != 0 {
		t.Fatalf("failed migration must roll back marker: %d, %v", applied, err)
	}
	if err := db.Exec("UPDATE service_records SET om_checklist = NULL WHERE id = 1").Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateMaintenanceTypes(db); err != nil {
			t.Fatal(err)
		}
	}
	var records []struct {
		ID          int
		RecordType  string
		PMChecklist sql.NullString
		OMChecklist sql.NullString
	}
	if err := db.Raw("SELECT id, record_type, pm_checklist, om_checklist FROM service_records ORDER BY id").Scan(&records).Error; err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 || records[0].RecordType != "OM" ||
		records[0].OMChecklist.String != "old checklist" || records[0].PMChecklist.String != "old checklist" ||
		records[1].RecordType != "PM" || records[1].OMChecklist.Valid ||
		records[2].RecordType != "OM" || records[2].OMChecklist.String != "deleted checklist" {
		t.Fatalf("incorrect migration: %+v", records)
	}
}

package main

import (
	"errors"
	"fmt"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

func migrateMaintenanceTypes(db *gorm.DB) error {
	var legacyColumns int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'service_records'
		AND column_name = 'pm_checklist'`).Scan(&legacyColumns).Error; err != nil {
		return fmt.Errorf("check legacy maintenance schema: %w", err)
	}

	return db.Transaction(func(tx *gorm.DB) error {
		const migration = "swap_om_pm_maintenance"
		var applied int64
		if err := tx.Model(&DataMigration{}).Where("name = ?", migration).Count(&applied).Error; err != nil {
			return err
		}
		if applied != 0 {
			return nil
		}
		if err := tx.Create(&DataMigration{Name: migration}).Error; err != nil {
			var mysqlErr *mysqlDriver.MySQLError
			if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
				return nil
			}
			return err
		}
		if legacyColumns != 0 {
			var conflicts int64
			if err := tx.Raw(`SELECT COUNT(*) FROM service_records
				WHERE pm_checklist IS NOT NULL AND om_checklist IS NOT NULL`).Scan(&conflicts).Error; err != nil {
				return err
			}
			if conflicts != 0 {
				return fmt.Errorf("maintenance migration: %d records have both checklist columns populated", conflicts)
			}
			if err := tx.Exec(`UPDATE service_records SET om_checklist = pm_checklist
				WHERE pm_checklist IS NOT NULL`).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`UPDATE service_records SET record_type = CASE record_type
			WHEN 'OM' THEN 'PM' WHEN 'PM' THEN 'OM' ELSE record_type END
			WHERE record_type IN ('OM', 'PM')`).Error
	})
}

package server

import (
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// lockActiveAPIKeyOwner serializes issuance against account status mutations.
func lockActiveAPIKeyOwner(db *gorm.DB, ownerID string) error {
	return activeAPIKeyOwner(db.Clauses(clause.Locking{Strength: "UPDATE"}), ownerID)
}

// Legacy service keys can be unowned, or attributed to a synthetic bootstrap
// actor. Preserve those cases while refusing every existing inactive owner.
func activeAPIKeyOwner(db *gorm.DB, ownerID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return nil
	}
	var owner AdminUser
	err := db.Select("id", "status").First(&owner, "id = ?", ownerID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner.Status != "" && owner.Status != StatusActive {
		return NewHTTPError(http.StatusConflict, "api_key_owner_inactive", "API key owner must be active")
	}
	return nil
}

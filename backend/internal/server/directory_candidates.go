package server

import (
	"sort"
	"strings"
	"time"
)

type contactSyncCandidate struct {
	Employee        *DirectoryEmployee `json:"employee,omitempty"`
	State           string             `json:"state"`
	AdminUser       *AdminUser         `json:"admin_user,omitempty"`
	MatchCandidates []AdminUser        `json:"match_candidates,omitempty"`
	KeyCount        int                `json:"key_count"`
}

func buildContactSyncCandidates(employees []DirectoryEmployee, admins []AdminUser, keysByOwner map[string]int, visibleAt time.Time, failed int, syncOK bool) []contactSyncCandidate {
	usersByID := make(map[string]AdminUser, len(admins))
	usersByName := make(map[string][]AdminUser)
	for _, user := range admins {
		usersByID[user.ID] = user
		usersByName[strings.TrimSpace(user.Name)] = append(usersByName[strings.TrimSpace(user.Name)], user)
	}
	rows := make([]contactSyncCandidate, 0, len(employees)+len(admins))
	suggestedUserIDs := make(map[string]bool)
	mappedUserIDs := make(map[string]bool)
	for i := range employees {
		employee := employees[i]
		// ponytail: latest run is memory-only; after restart preserve rows and suppress departures until a fresh successful sync.
		isVisible := !syncOK || failed > 0 || !employee.LastSeenAt.Before(visibleAt)
		candidate := contactSyncCandidate{Employee: &employee}
		if employee.AdminUserID != "" {
			mappedUserIDs[employee.AdminUserID] = true
			if user, exists := usersByID[employee.AdminUserID]; exists {
				candidate.AdminUser = &user
			}
			candidate.KeyCount = keysByOwner[employee.AdminUserID]
			candidate.State = "matched"
			if !isVisible && syncOK && failed == 0 {
				candidate.State = "departed"
			}
			rows = append(rows, candidate)
			continue
		}
		if !isVisible {
			continue
		}
		candidate.MatchCandidates = usersByName[strings.TrimSpace(employee.Name)]
		candidate.State = "new"
		if len(candidate.MatchCandidates) > 0 {
			candidate.State = "suggested"
			for _, user := range candidate.MatchCandidates {
				suggestedUserIDs[user.ID] = true
			}
		}
		rows = append(rows, candidate)
	}
	if syncOK && failed == 0 {
		for i := range admins {
			user := admins[i]
			if user.Status != StatusActive || mappedUserIDs[user.ID] || suggestedUserIDs[user.ID] {
				continue
			}
			rows = append(rows, contactSyncCandidate{State: "unseen", AdminUser: &user, KeyCount: keysByOwner[user.ID]})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].State != rows[j].State {
			return rows[i].State < rows[j].State
		}
		if rows[i].Employee != nil && rows[j].Employee != nil {
			return rows[i].Employee.Name < rows[j].Employee.Name
		}
		if rows[i].AdminUser != nil && rows[j].AdminUser != nil {
			return rows[i].AdminUser.Name < rows[j].AdminUser.Name
		}
		return rows[i].Employee != nil
	})
	return rows
}

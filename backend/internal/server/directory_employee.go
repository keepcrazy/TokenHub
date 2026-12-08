package server

import "time"

// DirectoryEmployee is the durable Feishu snapshot row. Account fields are
// intentionally kept here so synchronization never needs to update AdminUser.
type DirectoryEmployee struct {
	ID              string     `json:"id" gorm:"primaryKey"`
	Source          string     `json:"source" gorm:"not null"`
	ExternalID      string     `json:"external_id" gorm:"not null"`
	SourceMetadata  string     `json:"source_metadata,omitempty"`
	Name            string     `json:"name"`
	EmployeeNo      string     `json:"employee_no,omitempty"`
	JobTitle        string     `json:"job_title,omitempty"`
	PinyinFull      string     `json:"pinyin_full,omitempty"`
	Initials        string     `json:"initials,omitempty"`
	Username        string     `json:"username,omitempty"`
	Email           string     `json:"email,omitempty"`
	InitialPassword string     `json:"-"`
	ProjectID       string     `json:"project_id,omitempty"`
	JoinTime        int64      `json:"join_time,omitempty"`
	IsActivated     bool       `json:"is_activated"`
	IsResigned      bool       `json:"is_resigned"`
	IsFrozen        bool       `json:"is_frozen"`
	IsUnjoin        bool       `json:"is_unjoin"`
	IsExited        bool       `json:"is_exited"`
	Departments     string     `json:"departments,omitempty"`
	DepartmentPath  string     `json:"department_path,omitempty"`
	AdminUserID     string     `json:"admin_user_id,omitempty"`
	AssignedAt      *time.Time `json:"assigned_at,omitempty"`
	LastSeenAt      time.Time  `json:"last_seen_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

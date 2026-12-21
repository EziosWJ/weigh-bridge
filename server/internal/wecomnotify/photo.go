package wecomnotify

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

const (
	PhotoModeAll      = "all"
	PhotoModeSelected = "selected"
	PhotoModeNone     = "none"
)

// PhotoCamera is an active Server camera option shown on the bot config page.
type PhotoCamera struct {
	ID             int64  `json:"id"`
	PublicID       string `json:"publicId"`
	Name           string `json:"name"`
	CaptureEnabled bool   `json:"captureEnabled"`
	Enabled        bool   `json:"enabled"`
}

// CameraIDList stores the selected camera ids as a JSON array in PostgreSQL.
type CameraIDList []int64

func (l *CameraIDList) Scan(value any) error {
	if value == nil {
		*l = CameraIDList{}
		return nil
	}
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("unsupported camera id list value %T", value)
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return err
	}
	*l = CameraIDList(ids)
	return nil
}

func (l CameraIDList) Value() (driver.Value, error) {
	if l == nil {
		l = CameraIDList{}
	}
	data, err := json.Marshal([]int64(l))
	if err != nil {
		return nil, err
	}
	return string(data), nil
}

func normalizePhotoModeValue(value string) (string, bool) {
	switch value {
	case "", PhotoModeAll:
		return PhotoModeAll, true
	case PhotoModeSelected:
		return PhotoModeSelected, true
	case PhotoModeNone:
		return PhotoModeNone, true
	default:
		return "", false
	}
}

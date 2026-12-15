package misskey

import "time"

type DriveFile struct {
	ID           string    `json:"id"`
	CreatedAt    time.Time `json:"createdAt"`
	Name         string    `json:"name"`
	Type         string    `json:"type"`
	MD5          string    `json:"md5"`
	Size         int64     `json:"size"`
	URL          string    `json:"url"`
	ThumbnailURL string    `json:"thumbnailUrl"`
	FolderID     *string   `json:"folderId"`
}

type DriveFolder struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Name      string    `json:"name"`
	ParentID  *string   `json:"parentId"`
}

type DriveInfo struct {
	Capacity int64 `json:"capacity"`
	Usage    int64 `json:"usage"`
}

type Meta struct {
	MaxFileSize int64 `json:"maxFileSize"`
}

type User struct {
	ID       string  `json:"id"`
	Username string  `json:"username"`
	AvatarID *string `json:"avatarId"`
	BannerID *string `json:"bannerId"`
}

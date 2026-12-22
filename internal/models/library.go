package models

var LibraryStatuses = []string{"reading", "plan-to-read", "completed", "dropped"}

func IsValidLibraryStatus(status string) bool {
	for _, s := range LibraryStatuses {
		if s == status {
			return true
		}
	}
	return false
}

type AddLibraryRequest struct {
	MangaID int64  `json:"manga_id" binding:"required"`
	Status  string `json:"status" binding:"required"`
}

type UpdateProgressRequest struct {
	CurrentChapter *int   `json:"current_chapter" binding:"required,min=0"`
	Status         string `json:"status,omitempty"`
}

type LibraryItem struct {
	MangaID        int64  `json:"manga_id"`
	MangaTitle     string `json:"manga_title,omitempty"`
	Status         string `json:"status"`
	CurrentChapter int    `json:"current_chapter"`
	Version        int    `json:"version"`
}

type ReleaseChapterRequest struct {
	TotalChapters int32 `json:"total_chapters" binding:"required,min=1"`
}

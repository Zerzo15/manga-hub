package models

// entity
type Manga struct {
	ID            int64
	Title         string
	Author        string
	Genres        string
	Status        string
	TotalChapters int
	Description   string
}

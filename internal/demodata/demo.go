package demodata

import "github.com/lasofiko/LinkUp/internal/domain"

var Users = []domain.User{
	{ID: 1, Name: "Соня"},
	{ID: 2, Name: "Арина"},
	{ID: 3, Name: "Ваня"},
	{ID: 4, Name: "Оля"},
	{ID: 5, Name: "Demo"},
}

var Profiles = []domain.Profile{
	{UserID: 1, City: "Moscow", Interests: []domain.Interest{"Go", "Music"}, Available: true, Version: 1},
	{UserID: 2, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true, Version: 1},
	{UserID: 3, City: "Moscow", Available: false, Version: 1},
	{UserID: 4, City: "Moscow", Interests: []domain.Interest{"Chess"}, Available: true, Version: 1},
	{UserID: 5, City: "Moscow", Interests: []domain.Interest{"Chess"}, Available: true, Version: 1},
}

package utils

import (
	"math/rand"
	"time"
)

func GenerateShortURL() string {
	rand.Seed(time.Now().UnixNano())
	return "url_" + string(rune(rand.Intn(26)+65))
}

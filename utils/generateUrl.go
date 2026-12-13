package utils

import "math/rand/v2"

const (
	shortURLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	shortURLLength   = 8
)

func GenerateShortURL() string {
	b := make([]byte, shortURLLength)
	for i := range b {
		b[i] = shortURLAlphabet[rand.IntN(len(shortURLAlphabet))]
	}
	return "url_" + string(b)
}

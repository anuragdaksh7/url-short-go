package middleware

import (
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/anuragdaksh7/url-short-go/config"
	"github.com/anuragdaksh7/url-short-go/model"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"gorm.io/gorm"
)

var _config config.Config
var err error

func Init(cfg config.Config) {
	_config, err = config.LoadConfig(".")
	if err != nil {
		log.Fatal(err)
	}
}

func RequireAuth(c *gin.Context) {
	// Read Authorization header
	_config, err = config.LoadConfig(".")
	if err != nil {
		log.Fatal(err)
	}
	authHeader := c.GetHeader("Authorization")
	parts := strings.Fields(authHeader)

	if len(parts) != 2 || parts[0] != "Bearer" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Authorization header must be in format 'Bearer <token>'",
		})
		return
	}

	tokenString := parts[1]

	// Parse and validate JWT
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}

		return []byte(_config.JwtSecret), nil
	})

	// if err != nil || token == nil || !token.Valid {
	// 	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
	// 		"error": "Invalid or expired token",
	// 	})
	// 	return
	// }

	if err != nil {
		fmt.Println("JWT parsing error:", err)

		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Invalid or expired token",
		})
		return
	}

	if token == nil || !token.Valid {
		fmt.Println("JWT is invalid")
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	// Extract claims
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Invalid token claims",
		})
		return
	}

	email, ok := claims["email"].(string)
	if !ok || email == "" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Invalid email claim",
		})
		return
	}

	userIDF, ok := claims["id"].(float64)
	if !ok || userIDF <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Invalid user ID claim",
		})
		return
	}

	// Fetch user from database
	var user model.User

	userID := uint(userIDF)

	result := config.DB.First(&user, "id = ?", userID)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "User not found",
			})
			return
		}

		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to authenticate user",
		})
		return
	}

	// Verify email matches token
	if user.Email != email {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": "Invalid token",
		})
		return
	}

	// Store authenticated user in Gin context
	c.Set("user", user)

	c.Next()
}

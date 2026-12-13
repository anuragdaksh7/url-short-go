package main

import (
	"log"

	"github.com/anuragdaksh7/url-short-go/config"
	"github.com/anuragdaksh7/url-short-go/internal/link"
	"github.com/anuragdaksh7/url-short-go/internal/user"
	"github.com/anuragdaksh7/url-short-go/router"
)

var _config config.Config

func init() {
	var err error
	_config, err = config.LoadConfig(".")
	if err != nil {
		panic(err)
	}

	config.ConnectDB()
	config.SyncDB()
}

func main() {
	userSvc := user.NewService()
	linkSvc := link.NewService()

	userHandler := user.NewHandler(userSvc)
	linkHandler := link.NewHandler(linkSvc)

	router.InitRouter(userHandler, linkHandler)
	log.Fatal(router.Start("0.0.0.0:" + _config.PORT))
}

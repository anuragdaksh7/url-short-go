package link

import (
	"context"
	"time"

	"github.com/anuragdaksh7/url-short-go/config"
	"github.com/anuragdaksh7/url-short-go/model"
	"github.com/anuragdaksh7/url-short-go/utils"
	"gorm.io/gorm"
)

type service struct {
	timeout time.Duration
	DB      *gorm.DB
}

func NewService() Service {
	return &service{
		time.Duration(20) * time.Second,
		config.DB,
	}
}

func (s *service) CreateLink(c context.Context, req *CreateLinkReq, userID uint) (*CreateLinkRes, error) {
	var _link model.Link
	config.DB.First(&_link, "original_url = ? AND user_id = ?", req.OriginalURL, userID)

	if _link.ID != 0 {
		resp := &CreateLinkRes{
			ShortURL: _link.ShortURL,
		}
		return resp, nil
	}

	link := model.Link{
		UserID:         userID,
		OriginalURL:    req.OriginalURL,
		ShortURL:       utils.GenerateShortURL(),
		ExpirationDate: time.Now().AddDate(0, 0, 7),
	}
	res := config.DB.Create(&link)
	if res.Error != nil {
		return nil, res.Error
	}
	resp := &CreateLinkRes{
		ShortURL: link.ShortURL,
	}
	return resp, nil
}

func (s *service) GetLink(c context.Context, req *GetLinkRedirectReq) (*GetLinkRedirectRes, error) {
	var _link model.Link
	config.DB.First(&_link, "short_url = ?", req.ShortURL)

	if _link.ID == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	if time.Now().After(_link.ExpirationDate) {
		return nil, gorm.ErrRecordNotFound
	}

	resp := &GetLinkRedirectRes{
		OriginalURL: _link.OriginalURL,
	}
	return resp, nil
}

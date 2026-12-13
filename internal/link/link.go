package link

import "context"

type CreateLinkReq struct {
	OriginalURL string `json:"original_url"`
}

type CreateLinkRes struct {
	ShortURL string `json:"short_url"`
}

type GetLinkRedirectReq struct {
	ShortURL string `uri:"short_url" binding:"required"`
}

type GetLinkRedirectRes struct {
	OriginalURL string `json:"original_url"`
}

type Service interface {
	CreateLink(c context.Context, req *CreateLinkReq, userID uint) (*CreateLinkRes, error)
	GetLink(c context.Context, req *GetLinkRedirectReq) (*GetLinkRedirectRes, error)
}

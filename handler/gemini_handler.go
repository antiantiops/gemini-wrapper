package handler

import (
	"errors"
	"gemini-wrapper/model"
	"gemini-wrapper/service/gemini/gemini_impl"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
)

type AntigravityHandler struct {
	service *gemini_impl.GeminiService
}

func NewAntigravityHandler(service *gemini_impl.GeminiService) *AntigravityHandler {
	return &AntigravityHandler{service: service}
}

// HandleAsk handles POST /api/ask.
func (g *AntigravityHandler) HandleAsk(c *echo.Context) error {
	if g == nil || g.service == nil {
		return c.JSON(http.StatusInternalServerError, model.AskResponse{Error: "service not initialized"})
	}

	req := new(model.AskRequest)
	if err := c.Bind(req); err != nil {
		return c.JSON(http.StatusBadRequest, model.AskResponse{Error: "Invalid request format"})
	}

	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" {
		return c.JSON(http.StatusBadRequest, model.AskResponse{Error: "Question is required"})
	}

	answer, status, err := g.service.Ask(req.Question, req.Model)
	if err != nil {
		return c.JSON(quotaHTTPStatus(c, err), model.AskResponse{Error: err.Error(), Status: status})
	}

	return c.JSON(http.StatusOK, model.AskResponse{Answer: answer, Status: status})
}

// HandleGeminiAPI handles POST /v1beta/models/:model.
func (g *AntigravityHandler) HandleGeminiAPI(c *echo.Context) error {
	if g == nil || g.service == nil {
		return c.JSON(http.StatusInternalServerError, map[string]interface{}{
			"error": map[string]interface{}{
				"message": "service not initialized",
				"code":    500,
			},
		})
	}

	modelName := c.Param("model")

	var req model.GeminiAPIRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Invalid request body",
				"code":    400,
			},
		})
	}

	if len(req.Contents) == 0 || len(req.Contents[0].Parts) == 0 {
		return c.JSON(http.StatusBadRequest, map[string]interface{}{
			"error": map[string]interface{}{
				"message": "contents[0].parts[0].text is required",
				"code":    400,
			},
		})
	}

	question := strings.TrimSpace(req.Contents[0].Parts[0].Text)
	if question == "" {
		return c.JSON(http.StatusBadRequest, map[string]interface{}{
			"error": map[string]interface{}{
				"message": "text content cannot be empty",
				"code":    400,
			},
		})
	}
	req.Contents[0].Parts[0].Text = question

	answer, status, err := g.service.Ask(question, modelName)
	if err != nil {
		httpStatus := quotaHTTPStatus(c, err)
		return c.JSON(httpStatus, map[string]interface{}{
			"error": map[string]interface{}{
				"message": err.Error(),
				"code":    httpStatus,
			},
		})
	}

	responseModel := modelName
	if status != nil && strings.TrimSpace(status.Model) != "" {
		responseModel = status.Model
	}

	response := model.GeminiAPIResponse{
		Model:  responseModel,
		Status: status,
		Candidates: []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		}{
			{
				Content: struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				}{
					Parts: []struct {
						Text string `json:"text"`
					}{
						{Text: answer},
					},
				},
			},
		},
	}

	return c.JSON(http.StatusOK, response)
}

func quotaHTTPStatus(c *echo.Context, err error) int {
	var quota *gemini_impl.QuotaError
	if errors.As(err, &quota) {
		c.Response().Header().Set("Retry-After", quota.RetryAfter(time.Now()))
		return http.StatusTooManyRequests
	}
	return http.StatusInternalServerError
}

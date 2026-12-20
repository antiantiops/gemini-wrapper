package openai

import (
	"context"
	"gemini-wrapper/model"
)

type Service interface {
	ListModels(ctx context.Context) model.OpenAIModelListResponse
	CreateChatCompletionContext(ctx context.Context, req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionResponse, error)
	StreamChatCompletion(ctx context.Context, req model.OpenAIChatCompletionRequest, emit func(delta string) error) (model.OpenAIChatCompletionResponse, error)
	CreateCompletion(req model.OpenAICompletionRequest) (model.OpenAICompletionResponse, error)
	CreateResponse(req model.OpenAIResponseRequest) (model.OpenAIResponse, error)
	StreamResponse(ctx context.Context, req model.OpenAIResponseRequest, emit func(string) error) (model.OpenAIResponse, error)
}

type APIError struct {
	HTTPStatus int
	Type       string
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

package main

import (
	"log"
	"os"

	"gemini-wrapper/handler"
	"gemini-wrapper/router"
	"gemini-wrapper/service/agy_session"
	"gemini-wrapper/service/gemini/gemini_impl"
	"gemini-wrapper/service/openai"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

func main() {
	if _, ok := os.LookupEnv("ANTIGRAVITY_PLAIN_AGENT"); !ok {
		if err := os.Setenv("ANTIGRAVITY_PLAIN_AGENT", "true"); err != nil {
			log.Fatal(err)
		}
	}
	cleanupPlainHome, err := gemini_impl.SetupPlainHome(plainAgents)
	if err != nil {
		log.Fatal(err)
	}
	defer cleanupPlainHome()

	// Create Echo instance
	e := echo.New()

	// Middleware
	e.Use(middleware.RequestLogger())
	e.Use(middleware.Recover())
	e.Use(middleware.CORS("*"))

	// Initialize Antigravity CLI backend and OpenAI-compatible handlers
	geminiService := gemini_impl.NewAntigravityService()
	geminiHandler := handler.NewAntigravityHandler(geminiService)
	openAIAdapter := openai.NewAntigravityAdapter(geminiService)
	openAIHandler := handler.NewOpenAIHandler(openAIAdapter)

	sessionManager := agy_session.NewManagerWithQuota(geminiService)
	defer sessionManager.CloseAll()

	api := &router.API{
		Echo:               e,
		AntigravityHandler: geminiHandler,
		OpenAIHandler:      openAIHandler,
		SessionHandler:     handler.NewSessionHandler(sessionManager),
		OpenAIAPIKey:       os.Getenv("OPENAI_API_KEY"),
	}
	api.SetupRouter()

	// Start server
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	if err := e.Start(":" + port); err != nil {
		panic(err)
	}
}

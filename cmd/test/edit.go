package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"
	"google.golang.org/genai"
)

func main() {
	godotenv.Load("../../.env")
	godotenv.Load()

	ctx := context.Background()
	client, err := genai.NewClient(ctx, nil)
	if err != nil {
		log.Fatal(err)
	}

	model := "imagen-4.0-ultra-generate-001"
	
	refBytes, err := os.ReadFile("test.png")
	if err != nil {
		fmt.Println("Warning: no test.png")
		return // we need an image
	}

	refImg := &genai.Image{
		ImageBytes: refBytes,
		MIMEType:   "image/png",
	}

	refImages := []genai.ReferenceImage{
		// Let's try Raw reference or Style reference?
		// We want to keep the subject but change style. Maybe SubjectReference?
		genai.NewContentReferenceImage(refImg, 1),
	}

	res, err := client.Models.EditImage(ctx, model, "Make it a vintage MMORPG pixel-art sprite", refImages, &genai.EditImageConfig{
		EditMode: genai.EditModeDefault,
		OutputMIMEType: "image/png",
	})
	if err != nil {
		log.Fatalf("EditImage failed: %v", err)
	}

	if len(res.GeneratedImages) > 0 {
		img := res.GeneratedImages[0].Image
		fmt.Printf("Got Image\n")
		os.WriteFile("test_out.png", []byte(img.ImageBytes), 0644)
	} else {
		fmt.Println("No image returned.")
	}
}

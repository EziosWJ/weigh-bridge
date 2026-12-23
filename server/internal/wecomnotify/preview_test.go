package wecomnotify

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
)

func TestPreviewTextSamplesAndValidation(t *testing.T) {
	service := NewService(nil, nil, nil, nil)
	ctx := context.Background()
	for _, template := range []string{TextTemplateDetailed, TextTemplateSimple, TextTemplateSimpleMaterial, TextTemplateSimpleMaterialParty} {
		for _, stage := range []string{"first", "second"} {
			result, err := service.Preview(ctx, PreviewInput{Stage: stage, Format: WeightFormatText, TextTemplate: template})
			if err != nil {
				t.Fatalf("%s/%s preview: %v", template, stage, err)
			}
			if result.Format != WeightFormatText || result.Stage != stage || result.TextTemplate != template ||
				result.Text == "" || result.ImageDataURL != "" {
				t.Fatalf("%s/%s result = %+v", template, stage, result)
			}
			if strings.ContainsAny(result.Text, "−=") {
				t.Fatalf("%s/%s preview contains arithmetic symbols: %q", template, stage, result.Text)
			}
		}
	}
	detailed, _ := service.Preview(ctx, PreviewInput{Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateDetailed})
	for _, want := range []string{"毛重：31 吨", "皮重：12.5 吨", "扣减：1.5 吨", "净重：17 吨"} {
		if !strings.Contains(detailed.Text, want) {
			t.Fatalf("detailed preview missing %q: %q", want, detailed.Text)
		}
	}
	if strings.Index(detailed.Text, "毛重：") > strings.Index(detailed.Text, "皮重：") ||
		strings.Index(detailed.Text, "皮重：") > strings.Index(detailed.Text, "扣减：") ||
		strings.Index(detailed.Text, "扣减：") > strings.Index(detailed.Text, "净重：") {
		t.Fatalf("detailed return order is not gross/tare/deduction/net: %q", detailed.Text)
	}
	simple, _ := service.Preview(ctx, PreviewInput{Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateSimple})
	if want := "**晋A12345** 回磅完成，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; simple.Text != want {
		t.Fatalf("simple preview = %q, want %q", simple.Text, want)
	}
	material, _ := service.Preview(ctx, PreviewInput{Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateSimpleMaterial})
	if want := "**晋A12345** 回磅完成，物料 高粱，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; material.Text != want {
		t.Fatalf("simple-material preview = %q, want %q", material.Text, want)
	}
	materialParty, _ := service.Preview(ctx, PreviewInput{Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateSimpleMaterialParty})
	if want := "**晋A12345** 回磅完成，物料 高粱，供货方 供货方甲，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; materialParty.Text != want {
		t.Fatalf("simple-material-party preview = %q, want %q", materialParty.Text, want)
	}
	if _, err := service.Preview(ctx, PreviewInput{Stage: "third", Format: WeightFormatText}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid stage err = %v", err)
	}
	if _, err := service.Preview(ctx, PreviewInput{Stage: "first", Format: "voice"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid format err = %v", err)
	}
	if _, err := service.Preview(ctx, PreviewInput{Stage: "first", Format: WeightFormatText, TextTemplate: "weird"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid template err = %v", err)
	}
	custom, err := service.Preview(ctx, PreviewInput{
		Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateCustom,
		TextCustomTemplate: "{{plate}} 净重 {{net}}",
	})
	if err != nil {
		t.Fatalf("custom preview: %v", err)
	}
	if custom.TextTemplate != TextTemplateCustom || custom.Text != "晋A12345 净重 17 吨" {
		t.Fatalf("custom preview = %+v", custom)
	}
	if _, err := service.Preview(ctx, PreviewInput{
		Stage: "second", Format: WeightFormatText, TextTemplate: TextTemplateCustom,
		TextCustomTemplate: "{{missing}}",
	}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "{{missing}}") {
		t.Fatalf("invalid custom preview err = %v", err)
	}
	if _, err := service.Preview(ctx, PreviewInput{Stage: "first", Format: WeightFormatImage, TextTemplate: TextTemplateCustom}); err != nil {
		t.Fatalf("image preview must ignore empty custom template: %v", err)
	}
}

func TestPreviewImageReturnsDataURL(t *testing.T) {
	service := NewService(nil, nil, nil, nil)
	service.renderWeightCard = func(_ context.Context, card *agentprinter.WeightCard) ([]byte, error) {
		if card == nil || card.StageCode != "second" || card.Adjustment != "1.5" || card.Net != "17" {
			t.Fatalf("preview card = %+v", card)
		}
		return []byte("png-bytes"), nil
	}
	result, err := service.Preview(context.Background(), PreviewInput{Stage: "second", Format: WeightFormatImage})
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != WeightFormatImage || result.Text != "" || !strings.HasPrefix(result.ImageDataURL, "data:image/png;base64,") {
		t.Fatalf("image preview = %+v", result)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(result.ImageDataURL, "data:image/png;base64,"))
	if err != nil || string(raw) != "png-bytes" {
		t.Fatalf("decoded preview = %q, %v", raw, err)
	}
}

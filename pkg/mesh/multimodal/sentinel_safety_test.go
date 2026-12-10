package multimodal

import (
	"context"
	"errors"
	"testing"
)

func TestSentinels_NilReceiverNilClientAndNilContextFailClosed(t *testing.T) {
	var nilVideo *VideoSentinel
	if err := nilVideo.InterceptVideoGeneration(context.Background(), "j1", "script", []byte("data")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for nil VideoSentinel, got %v", err)
	}
	if err := (&VideoSentinel{}).InterceptVideoGeneration(context.Background(), "j1", "script", []byte("data")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for VideoSentinel with nil client, got %v", err)
	}

	var nilAudio *AudioSentinel
	if err := nilAudio.InterceptAudioGeneration(context.Background(), "j1", "script", []byte("data")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for nil AudioSentinel, got %v", err)
	}
	if err := (&AudioSentinel{}).InterceptAudioGeneration(context.Background(), "j1", "script", []byte("data")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for AudioSentinel with nil client, got %v", err)
	}

	mgr := NewSentinelManager(nil)
	if err := mgr.Video.InterceptVideoGeneration(context.TODO(), "j1", "script", []byte("frame")); err != nil {
		t.Fatalf("expected valid video interception with TODO/nil ctx to succeed, got %v", err)
	}
	if err := mgr.Audio.InterceptAudioGeneration(context.TODO(), "j1", "script", []byte("audio")); err != nil {
		t.Fatalf("expected valid audio interception with TODO/nil ctx to succeed, got %v", err)
	}
}

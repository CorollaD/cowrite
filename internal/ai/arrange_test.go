package ai

import (
	"slices"
	"strings"
	"testing"
)

func TestParsePlaces(t *testing.T) {
	for answer, want := range map[string][]int{
		`{"places":[{"image":1,"after":2,"sure":true,"why":"x"},{"image":2,"after":0}]}`:                       {1, 2, 2, 0},
		"<think>{maybe}</think>\n```json\n{\"places\":[{\"image\":1,\"after\":3}]}\n```":                       {1, 3},
		`{"places":[{"image":3,"after":1},{"image":1,"after":9},{"image":2,"after":1},{"image":2,"after":2}]}`: {2, 1},
		`{"places":[]}`: {},
	} {
		got, err := ParsePlaces(answer, 2, 3)
		flat := []int{}
		for _, p := range got {
			flat = append(flat, p.Image, p.After)
		}
		if err != nil || !slices.Equal(flat, want) {
			t.Errorf("%s: %v %v, want %v", answer, flat, err, want)
		}
	}
	for _, bad := range []string{"", "不知道", `{"places":"x"}`, `{"places":[`} {
		if _, err := ParsePlaces(bad, 2, 3); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestArrangePromptSaysWhatIsSeen(t *testing.T) {
	figures := []Figure{{Alt: "登录页", Name: "a.png", Now: 2}, {Name: "b.svg"}}
	blind := BuildArrangePrompt("[1] 正文", figures, nil, "zh")
	seeing := BuildArrangePrompt("[1] 正文", figures, map[int]bool{1: true}, "en")
	if !strings.Contains(blind, "你看不到图片内容") || !strings.Contains(blind, "图1：说明「登录页」，文件名 a.png，现在在第 2 块后面") {
		t.Error(blind)
	}
	if strings.Count(seeing, "这张看不到内容") != 1 || !strings.Contains(seeing, "英文") {
		t.Error(seeing)
	}
}

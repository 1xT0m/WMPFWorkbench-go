package main

import (
	"os"
	"strings"
	"testing"
)

func TestDevtoolsFrontendURLUsesPageTargetAndChineseLocale(t *testing.T) {
	source, err := readFileForTest("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(source, "/browser&targetType=browser") {
		t.Fatal("DevTools frontend must attach directly to the mini program page target")
	}
	if !strings.Contains(source, "--lang=zh-CN") {
		t.Fatal("DevTools frontend host must be started with Chinese locale")
	}
	if !strings.Contains(source, `/devtools/inspector.html?ws=`) {
		t.Fatal("DevTools frontend URL missing")
	}
}

func readFileForTest(name string) (string, error) {
	b, err := os.ReadFile(name)
	return string(b), err
}

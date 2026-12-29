package main

import "testing"

// TestRustFetchBundle 验证清单解析：核心三件套必得，可选组件（clippy/rustfmt/rust-src）尽量。
func TestRustFetchBundle(t *testing.T) {
	files, err := rustFetchBundle("1.99.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("组件数 = %d", len(files))
	for _, f := range files {
		if len(f.SHA256) != 64 {
			t.Errorf("%s 缺少 SHA256", f.Name)
		}
		t.Log(f.Name)
	}
	if len(files) < 3 {
		t.Fatalf("核心组件缺失，仅得 %d 个", len(files))
	}
	if len(files) != 6 {
		t.Logf("警告：期望 6 个组件，实得 %d（可选组件缺失时属正常）", len(files))
	}
}

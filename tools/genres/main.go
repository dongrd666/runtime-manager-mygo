// Command genres 生成 Windows 资源目标文件（.syso）：应用清单、文件属性的版本信息与图标。
//
// Go 工具链会自动链接主包目录下的 *.syso，因此 build.ps1 的流程是
// 「生成 syso → go build → 删除 syso」：syso 若常驻，requireAdministrator
// 清单会让 go run / go test 产出的临时程序也要求 UAC，开发循环被反复打断。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

// lcidZhCN 是简体中文的 LCID：资源管理器「属性 → 详细信息」优先展示该语言的字符串。
const lcidZhCN = 0x0804

func main() {
	var opts options
	flag.StringVar(&opts.manifestPath, "manifest", "", "应用清单 XML 路径（必填）")
	flag.StringVar(&opts.iconPath, "icon", "", "ICO 图标路径（留空则不嵌图标）")
	flag.StringVar(&opts.outPath, "out", "", "输出 .syso 路径（必填）")
	flag.StringVar(&opts.exeName, "exe", "runtime-manager.exe", "产物文件名，写入 OriginalFilename")
	flag.StringVar(&opts.name, "name", "", "产品名 / 文件说明")
	flag.StringVar(&opts.version, "version", "", "版本号，如 1.0.6")
	flag.StringVar(&opts.company, "company", "", "公司名")
	flag.StringVar(&opts.copyright, "copyright", "", "版权声明")
	flag.StringVar(&opts.comments, "comments", "", "备注")
	flag.StringVar(&opts.arch, "arch", "amd64", "目标架构：amd64 / arm64 / 386")
	flag.Parse()

	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "genres:", err)
		os.Exit(1)
	}
}

// options 生成资源所需的全部输入。
type options struct {
	manifestPath string
	iconPath     string
	outPath      string
	exeName      string
	name         string
	version      string
	company      string
	copyright    string
	comments     string
	arch         string
}

// run 组装资源集并写出 COFF 目标文件。
func run(o options) error {
	if o.manifestPath == "" || o.outPath == "" {
		return fmt.Errorf("-manifest 与 -out 为必填参数")
	}

	manifest, err := os.ReadFile(o.manifestPath)
	if err != nil {
		return fmt.Errorf("读取清单失败: %w", err)
	}

	var rs winres.ResourceSet
	// 清单以原始字节写入，保证与人工编写的 build/app.manifest 完全一致
	// （winres 自带的 XML 解析器会重排字段，表达不了 requireAdministrator）。
	if err := rs.Set(winres.RT_MANIFEST, winres.ID(1), winres.LCIDNeutral, manifest); err != nil {
		return fmt.Errorf("写入清单资源失败: %w", err)
	}

	vi := version.Info{}
	if o.version != "" {
		vi.SetFileVersion(o.version)
		vi.SetProductVersion(o.version)
	}
	for _, kv := range [][2]string{
		{version.ProductName, o.name},
		{version.FileDescription, o.name},
		{version.CompanyName, o.company},
		{version.LegalCopyright, o.copyright},
		{version.Comments, o.comments},
		{version.OriginalFilename, o.exeName},
	} {
		if kv[1] == "" {
			continue
		}
		if err := vi.Set(lcidZhCN, kv[0], kv[1]); err != nil {
			return fmt.Errorf("写入版本信息 %s 失败: %w", kv[0], err)
		}
	}
	rs.SetVersionInfo(vi)

	if o.iconPath != "" {
		icon, err := loadIcon(o.iconPath)
		if err != nil {
			return err
		}
		if err := rs.SetIcon(winres.ID(1), icon); err != nil {
			return fmt.Errorf("写入图标资源失败: %w", err)
		}
	}

	archID, ok := map[string]winres.Arch{
		"amd64": winres.ArchAMD64,
		"arm64": winres.ArchARM64,
		"386":   winres.ArchI386,
	}[o.arch]
	if !ok {
		return fmt.Errorf("不支持的架构 %q（可选 amd64 / arm64 / 386）", o.arch)
	}

	if dir := filepath.Dir(o.outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建输出目录失败: %w", err)
		}
	}
	f, err := os.Create(o.outPath)
	if err != nil {
		return fmt.Errorf("创建 %s 失败: %w", o.outPath, err)
	}
	if err := rs.WriteObject(f, archID); err != nil {
		f.Close()
		return fmt.Errorf("写出资源失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 %s 失败: %w", o.outPath, err)
	}
	return nil
}

// loadIcon 读取 ICO 文件（支持 PNG 压缩帧），保留其中各尺寸的原始图像。
func loadIcon(path string) (*winres.Icon, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开图标失败: %w", err)
	}
	defer f.Close()
	icon, err := winres.LoadICO(f)
	if err != nil {
		return nil, fmt.Errorf("解析图标 %s 失败: %w", path, err)
	}
	return icon, nil
}

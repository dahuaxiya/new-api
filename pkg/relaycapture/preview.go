package relaycapture

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// Detail 的偏移从正文开始，不允许单图读取越过正文访问元数据。
type Detail struct {
	*io.SectionReader
	io.Closer
}

const maxPreviewImages = 256

type Preview struct {
	Sample
	Bytes     int64          `json:"bytes"`
	Truncated bool           `json:"truncated"`
	Images    []PreviewImage `json:"images,omitempty"`
}

type PreviewImage struct {
	Index          int   `json:"index"`
	Bytes          int64 `json:"bytes"`
	offset, length int64
	lineBytes      int64
}

// imagePrefix 只识别采集器序列化后的内嵌图片。裸 Base64 覆盖 Claude/Gemini；绝不访问远程 URL。
func imagePrefix(b []byte) (int, bool) {
	if bytes.HasPrefix(b, []byte("data:image/")) {
		if n := bytes.Index(b, []byte(";base64,")); n >= 0 && !bytes.ContainsAny(b[:n], `\"`) {
			return n + len(";base64,"), true
		}
	}
	for _, magic := range []string{"iVBORw0KGgo", "/9j/", "R0lGOD", "UklGR"} {
		if bytes.HasPrefix(b, []byte(magic)) {
			return 0, true
		}
	}
	return 0, false
}

// Preview 扫描旧版和新版 writeSample 生成的扁平 JSON。逐字段限制预览，不让长请求挤掉后面的失败响应。
func (d *Detail) Preview(ctx context.Context) (*Preview, error) {
	const fieldLimit = 16 << 10
	checksLeft := maxPreviewImages
	p := &Preview{Bytes: d.Size()}
	r := bufio.NewReaderSize(io.NewSectionReader(d, 0, d.Size()), 64<<10)
	var out bytes.Buffer
	quoted, afterQuote := false, false
	remaining := fieldLimit
	var image *PreviewImage
	var padding int64
	for pos := int64(0); pos < d.Size(); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 保留足够前瞻，避免块边界截断转义符、UTF-8 或 data URI 前缀。
		if _, err := r.Peek(64); err != nil && err != io.EOF {
			return nil, err
		}
		b, _ := r.Peek(r.Buffered())
		if len(b) == 0 || out.Len() > 128<<10 {
			return nil, os.ErrInvalid
		}
		if afterQuote {
			afterQuote = false
			if skip, ok := imagePrefix(b[:min(len(b), 64)]); ok {
				image = &PreviewImage{Index: len(p.Images) + 1, offset: pos + int64(skip)}
				padding = 0
			}
		}
		n := bytes.IndexAny(b, `\"`)
		if n < 0 {
			n = len(b)
		}
		if n > 0 {
			if image != nil {
				// 填充可能跨块，也可能后接折行，只统计有效载荷末尾的等号。
				if n >= 2 || b[n-1] != '=' {
					padding = 0
				}
				padding += int64(bytes.Count(b[max(0, n-2):n], []byte("=")))
			} else {
				keep := min(n, remaining)
				if keep < n {
					for keep > 0 && !utf8.RuneStart(b[keep]) {
						keep--
					}
					p.Truncated = true
				}
				out.Write(b[:keep])
				remaining -= keep
			}
		} else {
			if image != nil {
				// 内层 JSON 的换行在日志中占三个字节。保留文件偏移，仅从编码长度中扣掉换行。
				if bytes.HasPrefix(b, []byte(`\\n`)) || bytes.HasPrefix(b, []byte(`\\r`)) {
					image.lineBytes += 3
					r.Discard(3)
					pos += 3
					continue
				}
				image.length = pos - image.offset
				encoded := image.length - image.lineBytes
				// 只为能返回位图的片段生成按钮。无效候选也要占用探测预算，
				// 否则大量伪造的 Data URI 会为一次预览产生无上限的随机读。
				valid := false
				if encoded > 0 && checksLeft > 0 {
					checksLeft--
					_, _, err := d.openBitmap(*image)
					valid = err == nil
				}
				if valid {
					image.Bytes = max(0, encoded*3/4-padding)
					p.Images = append(p.Images, *image)
					if remaining >= 16 {
						written, _ := fmt.Fprintf(&out, "[image %d]", image.Index)
						remaining -= written
					} else {
						p.Truncated = true
					}
				} else {
					p.Truncated = true
				}
				image = nil
			}
			if b[0] == '"' {
				quoted = !quoted
				remaining = fieldLimit
				out.WriteByte('"')
				n = 1
			} else {
				// 外层字符串里的 \" 是正文 JSON 的引号，不能因此重置字段预算。
				n = 2
				if len(b) > 1 && b[1] == 'u' {
					n = 6
				}
				if !quoted || len(b) < n {
					return nil, os.ErrInvalid
				}
				afterQuote = b[1] == '"'
				if remaining >= n {
					out.Write(b[:n])
					remaining -= n
				} else {
					remaining = 0
					p.Truncated = true
				}
			}
		}
		r.Discard(n)
		pos += int64(n)
	}
	if quoted || image != nil {
		return nil, os.ErrInvalid
	}
	if err := common.Unmarshal(out.Bytes(), &p.Sample); err != nil {
		return nil, err
	}
	return p, nil
}

// wrappedImage 只用于扫描阶段已确认含折行的片段。Base64 解码器会跳过换行，
// 因此可在原缓冲区内替换转义序列，无须为大图分配第二份字符串。
type wrappedImage struct {
	io.Reader
	remaining int
}

// Read 跨缓冲区边界保留尚未消费的转义字节数；扫描器已限定片段中只有换行转义。
func (r *wrappedImage) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	for i, c := range p[:n] {
		if r.remaining == 0 && c == '\\' {
			r.remaining = 3
		}
		if r.remaining > 0 {
			p[i] = '\n'
			r.remaining--
		}
	}
	return n, err
}

// Image 按服务端扫描得到的序号截取当前样本。只提供浏览器可识别的位图，拒绝 HTML、SVG 和任意偏移读取。
func (d *Detail) Image(ctx context.Context, index int) (io.Reader, string, error) {
	if index < 1 || index > maxPreviewImages {
		return nil, "", os.ErrInvalid
	}
	preview, err := d.Preview(ctx)
	if err != nil || index > len(preview.Images) {
		return nil, "", os.ErrNotExist
	}
	return d.openBitmap(preview.Images[index-1])
}

// openBitmap 预览和单图路由共用文件头检查，不信任请求自报的 MIME 类型。
// 只预读足以识别格式的字节，其余数据交给下载端按需读取。
func (d *Detail) openBitmap(img PreviewImage) (io.Reader, string, error) {
	encoding := base64.StdEncoding
	if (img.length-img.lineBytes)%4 != 0 {
		encoding = base64.RawStdEncoding
	}
	var src io.Reader = io.NewSectionReader(d, img.offset, img.length)
	if img.lineBytes > 0 {
		src = &wrappedImage{Reader: src}
	}
	data := bufio.NewReader(base64.NewDecoder(encoding, src))
	header, err := data.Peek(512)
	if err != nil && err != io.EOF {
		return nil, "", err
	}
	mime := http.DetectContentType(header)
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return data, mime, nil
	}
	return nil, "", os.ErrInvalid
}

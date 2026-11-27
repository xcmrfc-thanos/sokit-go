package utils

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DataFormat 数据格式转换工具。
//
// 「混合格式」：普通文本按 UTF-8 编码，方括号内为十六进制字节，例如 Hello[0D 0A] 表示 Hello\r\n。
// 文本 -> 字节 用 ParseMixedInput；字节 -> 文本 用 FormatMixed，两者可无损互转。
type DataFormat struct{}

const hexDigits = "0123456789ABCDEF"

// ParseHex 解析十六进制字符串。容忍常见写法：空白/逗号/冒号/短横线分隔，0x 前缀，如
// "48 65 6C"、"48656C"、"0x48,0x65"、"48:65:6c"。
func ParseHex(input string) ([]byte, error) {
	s := strings.NewReplacer("0x", " ", "0X", " ").Replace(input)
	out := make([]byte, 0, len(s)/2)
	var hi byte
	half := false
	for i, r := range s {
		var v byte
		switch {
		case r >= '0' && r <= '9':
			v = byte(r - '0')
		case r >= 'a' && r <= 'f':
			v = byte(r-'a') + 10
		case r >= 'A' && r <= 'F':
			v = byte(r-'A') + 10
		case r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == ',' || r == ':' || r == '-':
			if half {
				return nil, fmt.Errorf("位置 %d 处的十六进制字节不完整", i)
			}
			continue
		default:
			return nil, fmt.Errorf("位置 %d 处的字符 %q 不是有效的十六进制字符", i, r)
		}
		if half {
			out = append(out, hi<<4|v)
			half = false
		} else {
			hi, half = v, true
		}
	}
	if half {
		return nil, fmt.Errorf("十六进制字符个数必须是偶数")
	}
	return out, nil
}

// FormatHex 将字节格式化为 "48 65 6C"
func FormatHex(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	buf := make([]byte, 0, len(data)*3-1)
	for i, b := range data {
		if i > 0 {
			buf = append(buf, ' ')
		}
		buf = append(buf, hexDigits[b>>4], hexDigits[b&0x0F])
	}
	return string(buf)
}

// FormatMixed 将字节格式化为混合格式：可打印的 UTF-8 文本原样输出，其余字节以 [XX XX] 表示。
func FormatMixed(data []byte) string {
	var sb strings.Builder
	var pending []byte // 待以十六进制输出的字节
	flush := func() {
		if len(pending) > 0 {
			sb.WriteByte('[')
			sb.WriteString(FormatHex(pending))
			sb.WriteByte(']')
			pending = pending[:0]
		}
	}
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		printable := r != utf8.RuneError && r != '[' && r != ']' && (unicode.IsPrint(r) || r == ' ')
		if printable {
			flush()
			sb.Write(data[:size])
		} else {
			pending = append(pending, data[:size]...)
		}
		data = data[size:]
	}
	flush()
	return sb.String()
}

// DisplayText 供终端/日志显示：可打印文本原样，换行与制表保留，其余字节以 [XX] 表示，去掉末尾换行
func DisplayText(data []byte) string {
	var sb strings.Builder
	start := 0
	for i, b := range data {
		switch {
		case b == '\r' && i+1 < len(data) && data[i+1] == '\n':
			// CRLF 显示为换行；不输出 \r，避免终端光标回到行首打乱排版
			sb.WriteString(FormatMixed(data[start:i]))
			start = i + 1
		case b == '\n' || b == '\t':
			sb.WriteString(FormatMixed(data[start:i]))
			sb.WriteByte(b)
			start = i + 1
		}
	}
	sb.WriteString(FormatMixed(data[start:]))
	return strings.TrimRight(sb.String(), "\r\n")
}

// ParseMixedInput 解析混合格式输入（UTF-8 文本 + [HEX]）
func (df *DataFormat) ParseMixedInput(input string) ([]byte, error) {
	var result []byte
	for {
		open := strings.IndexByte(input, '[')
		closeIdx := strings.IndexByte(input, ']')
		if open < 0 {
			if closeIdx >= 0 {
				return nil, fmt.Errorf("未匹配的方括号")
			}
			return append(result, input...), nil
		}
		if closeIdx >= 0 && closeIdx < open {
			return nil, fmt.Errorf("未匹配的方括号")
		}
		result = append(result, input[:open]...)
		rest := input[open+1:]
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return nil, fmt.Errorf("未闭合的方括号")
		}
		if strings.IndexByte(rest[:end], '[') >= 0 {
			return nil, fmt.Errorf("嵌套的方括号不被支持")
		}
		hexData, err := ParseHex(rest[:end])
		if err != nil {
			return nil, fmt.Errorf("方括号内的十六进制格式错误: %v", err)
		}
		result = append(result, hexData...)
		input = rest[end+1:]
	}
}

// ASCII2Hex 将文本（支持混合格式）转换为十六进制，例如 "Hi[0D 0A]" -> "48 69 0D 0A"
func (df *DataFormat) ASCII2Hex(input string) (string, error) {
	data, err := df.ParseMixedInput(input)
	if err != nil {
		return "", err
	}
	return FormatHex(data), nil
}

// Hex2ASCII 将十六进制转换为文本；不可打印字节以 [XX] 表示，结果可原样再转回十六进制
func (df *DataFormat) Hex2ASCII(input string) (string, error) {
	data, err := ParseHex(input)
	if err != nil {
		return "", err
	}
	return FormatMixed(data), nil
}

// Hex2Bin 将十六进制字符串转换为二进制数据
func (df *DataFormat) Hex2Bin(input string) ([]byte, error) { return ParseHex(input) }

// Bin2Hex 将二进制数据转换为十六进制字符串
func (df *DataFormat) Bin2Hex(data []byte) string { return FormatHex(data) }

// Bin2ASCII 将二进制数据转换为文本显示（不可打印字节以 [XX] 表示）
func (df *DataFormat) Bin2ASCII(data []byte) string { return FormatMixed(data) }

// FormatHexDisplay 格式化十六进制显示，包装在方括号内
func (df *DataFormat) FormatHexDisplay(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	return "[" + FormatHex(data) + "]"
}

// ValidateHexString 验证十六进制字符串格式
func (df *DataFormat) ValidateHexString(input string) error {
	_, err := ParseHex(input)
	return err
}

// IsASCII 检查字符串是否为纯ASCII
func (df *DataFormat) IsASCII(s string) bool {
	for _, char := range s {
		if char > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// GetDataFormatInstance 获取数据格式转换实例
func GetDataFormatInstance() *DataFormat {
	return &DataFormat{}
}

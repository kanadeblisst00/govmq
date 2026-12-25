package govmq

import (
	"bufio"
	"errors"
	"image"
	"image/color"
	"io"
)

func rasterDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= 6000 && h <= 6000 && int64(w)*int64(h) <= 12000000
}

func wbmpHeader(reader *bufio.Reader) (image.Config, error) {
	if b, err := reader.ReadByte(); err != nil || b != 0 {
		return image.Config{}, errors.New("invalid_wbmp")
	}
	// Skip the extended header. Each WBMP dimension is limited to 2048.
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return image.Config{}, err
		}
		if b&128 == 0 {
			break
		}
	}
	read := func() (int, error) {
		n := 0
		for {
			b, err := reader.ReadByte()
			if err != nil {
				return 0, err
			}
			n = n<<7 | int(b&127)
			if n > 2048 {
				return 0, errors.New("invalid_wbmp")
			}
			if b&128 == 0 {
				return n, nil
			}
		}
	}
	w, err := read()
	if err != nil {
		return image.Config{}, err
	}
	h, err := read()
	if err != nil || w < 1 || h < 1 {
		return image.Config{}, errors.New("invalid_wbmp")
	}
	return image.Config{ColorModel: color.GrayModel, Width: w, Height: h}, nil
}
func configWBMP(r io.Reader) (image.Config, error) { return wbmpHeader(bufio.NewReader(r)) }
func decodeWBMP(r io.Reader) (image.Image, error) {
	reader := bufio.NewReader(r)
	cfg, err := wbmpHeader(reader)
	if err != nil || !rasterDimensions(cfg.Width, cfg.Height) {
		return nil, errors.New("invalid_wbmp")
	}
	rowSize := (cfg.Width + 7) / 8
	bits := make([]byte, rowSize*cfg.Height)
	if _, err := io.ReadFull(reader, bits); err != nil {
		return nil, err
	}
	out := image.NewGray(image.Rect(0, 0, cfg.Width, cfg.Height))
	for y := 0; y < cfg.Height; y++ {
		for x := 0; x < cfg.Width; x++ {
			if bits[y*rowSize+x/8]&(128>>uint(x%8)) != 0 {
				out.Pix[y*out.Stride+x] = 255
			}
		}
	}
	return out, nil
}

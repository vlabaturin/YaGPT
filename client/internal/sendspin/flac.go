package sendspin

import (
	"encoding/binary"
	"errors"
)

var errFLACNeedMore = errors.New("sendspin: incomplete FLAC frame")

// FLACDecoder is a small, allocation-bounded decoder for the FLAC subset used
// by Sendspin: integer PCM streams, including fixed and LPC subframes.
type FLACDecoder struct {
	buf        []byte
	ready      bool
	channels   int
	bits       int
	sampleRate int
}

func NewFLACDecoder() *FLACDecoder { return &FLACDecoder{} }

func (d *FLACDecoder) Reset() { *d = FLACDecoder{} }

// Push accepts arbitrary stream fragments and returns interleaved little-endian
// PCM16. A frame may span multiple Sendspin chunks.
func (d *FLACDecoder) Push(in []byte) ([]byte, error) {
	d.buf = append(d.buf, in...)
	if !d.ready {
		if len(d.buf) < 4 {
			return nil, nil
		}
		if string(d.buf[:4]) != "fLaC" {
			return nil, errors.New("sendspin: invalid FLAC signature")
		}
		pos := 4
		for {
			if len(d.buf) < pos+4 {
				return nil, nil
			}
			h := d.buf[pos]
			last := h&0x80 != 0
			n := int(d.buf[pos+1])<<16 | int(d.buf[pos+2])<<8 | int(d.buf[pos+3])
			if n > 1<<20 || len(d.buf) < pos+4+n {
				return nil, nil
			}
			if h&0x7f == 0 {
				if n < 34 {
					return nil, errors.New("sendspin: invalid FLAC streaminfo")
				}
				maxBlock := int(binary.BigEndian.Uint16(d.buf[pos+8 : pos+10]))
				if maxBlock < 1 {
					return nil, errors.New("sendspin: invalid FLAC block size")
				}
				x := binary.BigEndian.Uint64(d.buf[pos+18 : pos+26])
				d.sampleRate = int(x >> 44)
				d.channels = int((x>>41)&7) + 1
				d.bits = int((x>>36)&31) + 1
				if d.sampleRate < 1 || d.channels < 1 || d.channels > 8 || d.bits < 4 || d.bits > 32 {
					return nil, errors.New("sendspin: invalid FLAC format")
				}
			}
			pos += 4 + n
			if last {
				break
			}
		}
		d.buf = d.buf[pos:]
		d.ready = true
	}
	out := make([]byte, 0)
	for len(d.buf) > 0 {
		pcm, used, err := decodeFLACFrame(d.buf, d.channels, d.bits)
		if errors.Is(err, errFLACNeedMore) {
			break
		}
		if err != nil {
			return nil, err
		}
		d.buf = d.buf[used:]
		out = append(out, pcm...)
	}
	return out, nil
}

type flacBits struct {
	b []byte
	n int
}

func (r *flacBits) read(n int) (uint64, error) {
	if n < 0 || n > 64 || r.n+n > len(r.b)*8 {
		return 0, errFLACNeedMore
	}
	var v uint64
	for i := 0; i < n; i++ {
		v = v<<1 | uint64((r.b[(r.n+i)>>3]>>uint(7-((r.n+i)&7)))&1)
	}
	r.n += n
	return v, nil
}
func (r *flacBits) signed(n int) (int64, error) {
	v, err := r.read(n)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, nil
	}
	if v&(uint64(1)<<uint(n-1)) != 0 {
		v |= ^uint64(0) << uint(n)
	}
	return int64(v), nil
}
func (r *flacBits) unary() (int, error) {
	n := 0
	for {
		v, e := r.read(1)
		if e != nil {
			return 0, e
		}
		if v == 1 {
			return n, nil
		}
		n++
		if n > 1<<20 {
			return 0, errors.New("sendspin: FLAC unary overflow")
		}
	}
}
func rice(r *flacBits, k int) (int64, error) {
	q, e := r.unary()
	if e != nil {
		return 0, e
	}
	rem, e := r.read(k)
	if e != nil {
		return 0, e
	}
	u := (uint64(q) << uint(k)) | rem
	if u&1 == 0 {
		return int64(u >> 1), nil
	}
	return -int64((u >> 1) + 1), nil
}
func signedCode(r *flacBits, n int) (int64, error) { return r.signed(n) }

func decodeFLACFrame(data []byte, channels, streamBits int) ([]byte, int, error) {
	r := &flacBits{b: data}
	v, e := r.read(14)
	if e != nil {
		return nil, 0, e
	}
	if v != 0x3ffe {
		return nil, 0, errors.New("sendspin: invalid FLAC frame sync")
	}
	if _, e = r.read(1); e != nil {
		return nil, 0, e
	}
	blocking, e := r.read(1)
	if e != nil {
		return nil, 0, e
	}
	bc, e := r.read(4)
	if e != nil {
		return nil, 0, e
	}
	sr, e := r.read(4)
	if e != nil {
		return nil, 0, e
	}
	ca, e := r.read(4)
	if e != nil {
		return nil, 0, e
	}
	ss, e := r.read(3)
	if e != nil {
		return nil, 0, e
	}
	if _, e = r.read(1); e != nil {
		return nil, 0, e
	}
	if _, e = flacUTF8(r); e != nil {
		return nil, 0, e
	}
	block := 0
	switch bc {
	case 1:
		block = 192
	case 2, 3, 4, 5:
		block = 576 << uint(bc-2)
	case 6:
		x, er := r.read(8)
		e = er
		block = int(x) + 1
	case 7:
		x, er := r.read(16)
		e = er
		block = int(x) + 1
	case 8, 9, 10:
		block = 256 << uint(bc-8)
	case 0:
		return nil, 0, errors.New("sendspin: reserved FLAC block size")
	}
	if e != nil {
		return nil, 0, e
	}
	if blocking == 1 {
		if _, e = r.read(1); e != nil {
			return nil, 0, e
		}
	}
	switch sr {
	case 12:
		_, e = r.read(8)
	case 13:
		_, e = r.read(16)
	case 14:
		_, e = r.read(16)
	}
	if e != nil {
		return nil, 0, e
	}
	if _, e = r.read(8); e != nil {
		return nil, 0, e
	}
	bits := streamBits
	switch ss {
	case 1:
		bits = 8
	case 2:
		bits = 12
	case 4:
		bits = 16
	case 5:
		bits = 20
	case 6:
		bits = 24
	case 0:
	case 3, 7:
		return nil, 0, errors.New("sendspin: invalid FLAC sample size")
	}
	ch := channels
	assign := int(ca)
	if assign <= 7 {
		ch = assign + 1
	} else if assign > 10 {
		return nil, 0, errors.New("sendspin: invalid FLAC channel assignment")
	}
	pcm := make([][]int32, ch)
	for i := 0; i < ch; i++ {
		bps := bits
		if assign == 8 && i == 1 || assign == 10 && i == 1 {
			bps++
		}
		if assign == 9 && i == 0 {
			bps++
		}
		pcm[i], e = flacSubframe(r, block, bps)
		if e != nil {
			return nil, 0, e
		}
	}
	if assign == 8 {
		for i := range pcm[0] {
			pcm[1][i] = pcm[0][i] - pcm[1][i]
		}
	} else if assign == 9 {
		for i := range pcm[0] {
			pcm[0][i] += pcm[1][i]
		}
	} else if assign == 10 {
		for i := range pcm[0] {
			mid := int64(pcm[0][i])
			side := int64(pcm[1][i])
			mid = (mid << 1) | (side & 1)
			pcm[0][i] = int32((mid + side) / 2)
			pcm[1][i] = int32((mid - side) / 2)
		}
	}
	if r.n%8 != 0 {
		r.n = (r.n + 7) &^ 7
	}
	if _, e = r.read(16); e != nil {
		return nil, 0, e
	}
	used := (r.n + 7) / 8
	out := make([]byte, block*ch*2)
	p := 0
	for i := 0; i < block; i++ {
		for j := 0; j < ch; j++ {
			v := int64(pcm[j][i])
			if bits > 16 {
				v >>= uint(bits - 16)
			} else {
				v <<= uint(16 - bits)
			}
			if v > 32767 {
				v = 32767
			}
			if v < -32768 {
				v = -32768
			}
			binary.LittleEndian.PutUint16(out[p:], uint16(int16(v)))
			p += 2
		}
	}
	return out, used, nil
}

func flacUTF8(r *flacBits) (uint64, error) {
	v, e := r.read(8)
	if e != nil {
		return 0, e
	}
	n := 1
	for v&0x80 != 0 {
		n++
		v <<= 1
	}
	for i := 1; i < n; i++ {
		x, er := r.read(8)
		if er != nil {
			return 0, er
		}
		if x&0xc0 != 0x80 {
			return 0, errors.New("sendspin: invalid FLAC UTF-8 number")
		}
		v = (v << 6) | (x & 0x3f)
	}
	return v, nil
}
func flacSubframe(r *flacBits, n, bps int) ([]int32, error) {
	if _, e := r.read(1); e != nil {
		return nil, e
	}
	wasted := 0
	v, e := r.read(1)
	if e != nil {
		return nil, e
	}
	if v == 1 {
		wasted, e = r.unary()
		if e != nil {
			return nil, e
		}
		bps -= wasted + 1
	}
	typ, e := r.read(6)
	if e != nil {
		return nil, e
	}
	if bps < 1 {
		return nil, errors.New("sendspin: invalid FLAC wasted bits")
	}
	out := make([]int32, n)
	switch {
	case typ == 0:
		x, e := r.signed(bps)
		if e != nil {
			return nil, e
		}
		for i := range out {
			out[i] = int32(x)
		}
	case typ == 1:
		for i := range out {
			x, er := r.signed(bps)
			if er != nil {
				return nil, er
			}
			out[i] = int32(x)
		}
	case typ >= 8 && typ <= 12:
		ord := int(typ - 8)
		for i := 0; i < ord; i++ {
			x, er := r.signed(bps)
			if er != nil {
				return nil, er
			}
			out[i] = int32(x)
		}
		if e = flacResidual(r, out, ord); e != nil {
			return nil, e
		}
		for i := ord; i < n; i++ {
			switch ord {
			case 0:
			case 1:
				out[i] += out[i-1]
			case 2:
				out[i] += 2*out[i-1] - out[i-2]
			case 3:
				out[i] += 3*out[i-1] - 3*out[i-2] + out[i-3]
			case 4:
				out[i] += 4*out[i-1] - 6*out[i-2] + 4*out[i-3] - out[i-4]
			}
		}
	case typ >= 32:
		ord := int(typ - 31)
		if ord > 32 {
			return nil, errors.New("sendspin: invalid FLAC LPC order")
		}
		for i := 0; i < ord; i++ {
			x, er := r.signed(bps)
			if er != nil {
				return nil, er
			}
			out[i] = int32(x)
		}
		prec, er := r.read(4)
		if er != nil {
			return nil, er
		}
		if prec == 15 {
			return nil, errors.New("sendspin: invalid FLAC LPC precision")
		}
		shift, er := r.signed(5)
		if er != nil {
			return nil, er
		}
		coef := make([]int64, ord)
		for i := range coef {
			coef[i], er = r.signed(int(prec) + 1)
			if er != nil {
				return nil, er
			}
		}
		if e = flacResidual(r, out, ord); e != nil {
			return nil, e
		}
		for i := ord; i < n; i++ {
			var sum int64
			for j := 0; j < ord; j++ {
				sum += coef[j] * int64(out[i-j-1])
			}
			if shift >= 0 {
				sum >>= uint(shift)
			} else {
				sum <<= uint(-shift)
			}
			out[i] = int32(sum)
		}
	default:
		return nil, errors.New("sendspin: unsupported FLAC subframe")
	}
	if wasted > 0 {
		for i := range out {
			out[i] <<= uint(wasted + 1)
		}
	}
	return out, nil
}
func flacResidual(r *flacBits, out []int32, order int) error {
	m, e := r.read(2)
	if e != nil {
		return e
	}
	if m > 1 {
		return errors.New("sendspin: invalid FLAC residual coding")
	}
	po, e := r.read(4)
	if e != nil {
		return e
	}
	for part := 0; part < (1 << po); part++ {
		count := len(out) >> uint(po)
		if part == 0 {
			count -= order
		}
		var k uint64
		if m == 0 {
			k, e = r.read(4)
		} else {
			k, e = r.read(5)
		}
		if e != nil {
			return e
		}
		if (m == 0 && k == 15) || (m == 1 && k == 31) {
			raw, e := r.read(5)
			if e != nil {
				return e
			}
			for i := 0; i < count; i++ {
				x, er := r.signed(int(raw))
				if er != nil {
					return er
				}
				out[order+i+part*(len(out)>>uint(po))] = int32(x)
			}
		} else {
			for i := 0; i < count; i++ {
				x, er := rice(r, int(k))
				if er != nil {
					return er
				}
				out[order+i+part*(len(out)>>uint(po))] = int32(x)
			}
		}
	}
	return nil
}

func DecodeFLAC(data []byte) ([]byte, error) {
	d := NewFLACDecoder()
	out, e := d.Push(data)
	if e != nil {
		return nil, e
	}
	if len(d.buf) > 0 {
		return nil, errFLACNeedMore
	}
	return out, nil
}

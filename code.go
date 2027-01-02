package khqrapi

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Read
	_ "image/png"  // Read
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"rsc.io/qr"
)

// field [Private]: writes one field of a KHQR: tag, length, value.
func field(tag, value string) string {
	return fmt.Sprintf("%s%02d%s", tag, len([]rune(value)), value)
}

// split [Private]: reads the fields of a KHQR.
func split(text string) (map[string]string, error) {
	fields, letters := map[string]string{}, []rune(text)
	for len(letters) > 0 {
		if len(letters) < 4 {
			return nil, errors.New("khqr-api: this is not the text of a KHQR")
		}
		size, err := strconv.Atoi(string(letters[2:4]))
		if err != nil || size < 0 || len(letters) < 4+size {
			return nil, errors.New("khqr-api: this is not the text of a KHQR")
		}
		fields[string(letters[:2])], letters = string(letters[4:4+size]), letters[4+size:]
	}
	return fields, nil
}

// checksum [Private]: CRC-16 of a KHQR.
func checksum(text string) string {
	crc := uint16(0xFFFF)
	for _, b := range []byte(text) {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return fmt.Sprintf("%04X", crc)
}

// receiver [Private]: who gets the money: fields of the KHQR before and after the amount.
type receiver struct{ account, category, name, city string }

// receiver [Private]: reads Config.QR, or uses Account, Name and City.
func (c Config) receiver() (receiver, error) {
	r := receiver{account: field("29", field("00", c.Account)), category: "5999", name: c.Name, city: c.City}
	if c.QR != "" {
		text := strings.TrimSpace(c.QR)
		fields, err := split(text)
		if err != nil {
			return r, err
		}
		if len(text) < 8 || !strings.EqualFold(checksum(text[:len(text)-4]), fields["63"]) {
			return r, errors.New("khqr-api: QR is not complete, copy it again")
		}
		switch {
		case fields["29"] != "":
			r.account = field("29", fields["29"])
		case fields["30"] != "":
			r.account = field("30", fields["30"])
		default:
			return r, errors.New("khqr-api: QR has no Bakong account")
		}
		r.category, r.name, r.city = fields["52"], fields["59"], fields["60"]
	} else if name, bank, ok := strings.Cut(c.Account, "@"); !ok || name == "" || bank == "" || strings.Contains(bank, "@") || !plain(c.Account, 32) {
		return r, errors.New(`khqr-api: Account must look like "name@bank", or set QR`)
	}
	if !plain(r.name, 25) || !plain(r.city, 15) {
		return r, errors.New("khqr-api: Name (25 letters at most) and City (15) must be English letters")
	}
	return r, nil
}

// receiverOf [Private]: reads an account "name@bank", or the text of a KHQR.
func receiverOf(account, name, city string) (receiver, error) {
	c := Config{Account: strings.TrimSpace(account), Name: strings.TrimSpace(name), City: strings.TrimSpace(city)}
	if strings.HasPrefix(c.Account, "000201") {
		c.QR = c.Account
	}
	if c.City == "" {
		c.City = "Phnom Penh"
	}
	return c.receiver()
}

// Check [Public]: tells if a person can get money on this account; account is "name@bank" or the text of a KHQR.
func Check(account, name, city string) error {
	_, err := receiverOf(account, name, city)
	return err
}

// Picture [Public]: draws the KHQR of an account without an amount; id is "name@bank", owner the name on the account.
func Picture(account, name, city string) (png []byte, id, owner string, err error) {
	to, err := receiverOf(account, name, city)
	if err != nil {
		return nil, "", "", err
	}
	text := strings.TrimSpace(account)
	if !strings.HasPrefix(text, "000201") {
		text = field("00", "01") + field("01", "11") + to.account + field("52", to.category) + field("53", "840") + field("58", "KH") + field("59", to.name) + field("60", to.city) + "6304"
		text += checksum(text)
	}
	if outer, err := split(to.account); err == nil {
		for _, value := range outer {
			if inner, err := split(value); err == nil {
				id = inner["00"]
			}
		}
	}
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, "", "", err
	}
	return code.PNG(), id, to.name, nil
}

// Read [Public]: reads a picture (JPEG or PNG) of a KHQR; text is for Order.Account, name is the owner of the account.
func Read(picture io.Reader) (text, name string, err error) {
	content, err := io.ReadAll(io.LimitReader(picture, 8<<20))
	if err != nil {
		return "", "", err
	}
	// The size first, a small file can be a huge picture.
	if size, _, err := image.DecodeConfig(bytes.NewReader(content)); err != nil || size.Width*size.Height > 8_000_000 {
		return "", "", ErrPicture
	}
	photo, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return "", "", ErrPicture
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(photo)
	if err != nil {
		return "", "", ErrPicture
	}
	found, err := qrcode.NewQRCodeReader().Decode(bitmap, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		return "", "", ErrPicture
	}
	text = strings.TrimSpace(found.GetText())
	if !strings.HasPrefix(text, "000201") {
		return "", "", ErrPicture
	}
	to, err := receiverOf(text, "", "")
	if err != nil {
		return "", "", ErrPicture
	}
	return text, to.name, nil
}

// ErrPicture [Public]: Read found no KHQR.
var ErrPicture = errors.New("there is no KHQR in this picture, choose a sharp picture of the whole code")

// plain [Private]: tells if the text has only English letters, numbers and signs.
func plain(text string, most int) bool {
	return text != "" && len(text) <= most && !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' })
}

// code [Private]: returns the text of a KHQR with an amount.
func (r receiver) code(amount int64, currency, number string, now, end time.Time) string {
	kind, value := "116", strconv.FormatInt(amount, 10)
	if currency == "USD" {
		kind, value = "840", strconv.FormatInt(amount/100, 10)
		if amount%100 != 0 {
			value += fmt.Sprintf(".%02d", amount%100)
		}
	}
	text := field("00", "01") + field("01", "12") + r.account + field("52", r.category) + field("53", kind) + field("54", value) +
		field("58", "KH") + field("59", r.name) + field("60", r.city) + field("62", field("01", number)) +
		field("99", field("00", strconv.FormatInt(now.UnixMilli(), 10))+field("01", strconv.FormatInt(end.UnixMilli(), 10))) + "6304"
	return text + checksum(text)
}

// hash [Private]: the name of a payment at Bakong.
func hash(code string) string {
	sum := md5.Sum([]byte(code))
	return hex.EncodeToString(sum[:])
}

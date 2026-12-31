package deck

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/herlanai/omnix/internal/ooxml"
)

const (
	pt    = 12700
	ink   = "0D302F"
	paper = "F5F6F0"
	teal  = "08766E"
)

// Approximate the line count conservatively in typographic points. Native
// clients can reflow text with different local font substitutions.
func lines(s string, width, size int) int {
	if s == "" {
		return 0
	}
	count, used := 1, 0.0
	for _, r := range s {
		if r == '\n' {
			count++
			used = 0
			continue
		}
		weight := 1.05
		switch {
		case unicode.IsSpace(r):
			weight = 0.34
		case strings.ContainsRune("il!.,:;|'", r):
			weight = 0.33
		case strings.ContainsRune("MW@%", r):
			weight = 0.94
		case r < 128 && unicode.IsUpper(r):
			weight = 0.75
		case r < 128:
			weight = 0.60
		}
		used += weight * float64(size)
		if used > float64(width) {
			count++
			used = weight * float64(size)
		}
	}
	return count
}

type canvas struct {
	strings.Builder
	id  int
	err error
}

func (c *canvas) text(label string, x, y, w, h, size int, bold bool, color, text string) {
	if text == "" || c.err != nil {
		return
	}
	if !utf8.ValidString(text) || x < 0 || y < 0 || x+w > 960 || y+h > 540 || float64(lines(text, w, size)*size)*1.32 > float64(h) {
		c.err = fmt.Errorf("%s exceeds the layout, shorten it or split this slide", label)
		return
	}
	c.id++
	fmt.Fprintf(c, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln><a:noFill/></a:ln></p:spPr><p:txBody><a:bodyPr wrap="square" anchor="ctr" lIns="0" tIns="0" rIns="0" bIns="0"><a:noAutofit/></a:bodyPr><a:lstStyle/>`, c.id, ooxml.Escape(label), x*pt, y*pt, w*pt, h*pt)
	for _, line := range strings.Split(text, "\n") {
		fmt.Fprintf(c, `<a:p><a:pPr><a:buNone/></a:pPr><a:r><a:rPr lang="en-US" altLang="zh-CN" sz="%d" b="%t"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="Arial"/><a:ea typeface="PingFang SC"/></a:rPr><a:t>%s</a:t></a:r></a:p>`, size*100, bold, color, ooxml.Escape(line))
	}
	c.WriteString("</p:txBody></p:sp>")
}

func addSlide(p *ooxml.Package, n int, s Slide) error {
	if strings.TrimSpace(s.Title) == "" {
		return errors.New("missing title")
	}
	modes := 0
	for _, m := range []bool{len(s.Points) > 0, s.Chart != nil, len(s.Image) > 0} {
		if m {
			modes++
		}
	}
	if modes > 1 {
		return errors.New("use only one of points, chart or image")
	}
	c := &canvas{id: 1}
	bg := paper
	refs := []ooxml.Rel{rel("slideLayout", "../slideLayouts/slideLayout1.xml"), rel("notesSlide", fmt.Sprintf("../notesSlides/notesSlide%d.xml", n))}
	switch {
	case n == 1:
		bg = ink
		titleSize := 52
		for titleSize > 42 && lines(s.Title, 760, titleSize) > 1 {
			titleSize -= 2
		}
		c.text("Title", 60, 136, 840, 144, titleSize, true, "FFFFFF", s.Title)
		c.text("Subtitle", 62, 284, 830, 94, 23, false, "A3E9CC", s.Body)
	case s.Chart != nil:
		c.text("Title", 56, 30, 848, 62, 33, true, ink, s.Title)
		top := 102
		if s.Body != "" {
			c.text("Summary", 58, 100, 844, 62, 19, false, "365D59", s.Body)
			top = 172
		}
		refs = append(refs, rel("chart", fmt.Sprintf("../charts/chart%d.xml", n)))
		if err := c.chart(p, n, top, *s.Chart); err != nil {
			return err
		}
	case len(s.Image) > 0:
		c.text("Title", 54, 72, 385, 148, 34, true, ink, s.Title)
		c.text("Body", 55, 224, 376, 240, 20, false, "365D59", s.Body)
		info, format, err := image.DecodeConfig(bytes.NewReader(s.Image))
		if err != nil || (format != "png" && format != "jpeg") || info.Width < 1 || info.Height < 1 || info.Width > 16000 || info.Height > 16000 {
			return errors.New("invalid PNG or JPEG")
		}
		name := fmt.Sprintf("media/image%d.%s", n, format)
		p.Add("ppt/"+name, "image/"+format, s.Image)
		refs = append(refs, rel("image", "../"+name))
		scale := math.Min(435/float64(info.Width), 440/float64(info.Height))
		w, h := max(1, int(float64(info.Width)*scale)), max(1, int(float64(info.Height)*scale))
		c.id++
		fmt.Fprintf(c, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="Image"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="rId3"/><a:stretch><a:fillRect/></a:stretch></p:blipFill><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>`, c.id, (686-w/2)*pt, (270-h/2)*pt, w*pt, h*pt)
	case len(s.Points) > 0:
		if len(s.Points) > 5 {
			return errors.New("at most five points per slide")
		}
		c.text("Title", 56, 34, 848, 70, 34, true, ink, s.Title)
		start := 128
		if s.Body != "" {
			c.text("Summary", 58, 110, 842, 58, 19, false, "365D59", s.Body)
			start = 184
		}
		step := (502 - start) / len(s.Points)
		for i, item := range s.Points {
			if strings.TrimSpace(item) == "" {
				return errors.New("empty point")
			}
			c.text("Number", 60, start+i*step, 58, step-6, 19, true, teal, fmt.Sprintf("%02d", i+1))
			c.text("Point", 128, start+i*step, 770, step-6, 21, false, ink, item)
		}
	default:
		if strings.TrimSpace(s.Body) == "" {
			return errors.New("missing slide content")
		}
		c.text("Title", 58, 52, 844, 124, 40, true, teal, s.Title)
		c.text("Body", 60, 186, 814, 286, 25, false, ink, s.Body)
	}
	if c.err != nil {
		return c.err
	}
	xml := `<p:sld ` + ns + `><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="` + bg + `"/></a:solidFill><a:effectLst/></p:bgPr></p:bg>` + tree + c.String() + `</p:spTree></p:cSld>` + inherit + `</p:sld>`
	p.XML(fmt.Sprintf("ppt/slides/slide%d.xml", n), prefix+"slide+xml", xml)
	p.XML(fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", n), "", ooxml.Rels(refs...))
	return addNotes(p, n, s.Notes)
}

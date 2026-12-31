// Package deck produces 16:9 PowerPoint presentations with native text,
// editable charts, embedded Excel data, speaker notes and optional images.
package deck

import (
	"errors"
	"fmt"
	"strings"

	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/ooxml"
)

const (
	MIME    = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	prefix  = "application/vnd.openxmlformats-officedocument.presentationml."
	ns      = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="` + ooxml.R + `"`
	tree    = `<p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`
	colors  = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`
	inherit = `<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>`
)

type Presentation struct {
	Title    string
	Subtitle string
	Slides   []Slide
}

type Slide struct {
	Title string
	Body  string
	// Choose at most one of Points, Chart or Image.
	Points []string
	Chart  *data.Report
	Image  []byte
	Notes  []string
}

func rel(kind, target string) ooxml.Rel { return ooxml.Rel{Kind: kind, Path: target} }

// Bytes adds a title slide, followed by up to 50 content slides. Excess
// text is an actionable error rather than being silently truncated.
func (d Presentation) Bytes() ([]byte, error) {
	if strings.TrimSpace(d.Title) == "" || len(d.Slides) > 50 {
		return nil, errors.New("deck: need a title and at most 50 slides")
	}
	p := ooxml.New()
	p.XML("_rels/.rels", "", ooxml.Rels(rel("officeDocument", "ppt/presentation.xml")))
	master(p)
	refs := []ooxml.Rel{rel("slideMaster", "slideMasters/slideMaster1.xml"), rel("notesMaster", "notesMasters/notesMaster1.xml"), rel("presProps", "presProps.xml")}
	var ids strings.Builder
	slides := append([]Slide{{Title: d.Title, Body: d.Subtitle}}, d.Slides...)
	var imageBytes int
	for i, s := range slides {
		n := i + 1
		imageBytes += len(s.Image)
		if imageBytes > 32<<20 {
			return nil, errors.New("deck: combined images exceed 32 MiB")
		}
		refs = append(refs, rel("slide", fmt.Sprintf("slides/slide%d.xml", n)))
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, len(refs))
		if err := addSlide(p, n, s); err != nil {
			return nil, fmt.Errorf("deck: slide %d: %w", n, err)
		}
	}
	p.XML("ppt/presentation.xml", MIME+".main+xml", `<p:presentation `+ns+`><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:notesMasterIdLst><p:notesMasterId r:id="rId2"/></p:notesMasterIdLst><p:sldIdLst>`+ids.String()+`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000" type="screen16x9"/><p:notesSz cx="6858000" cy="9144000"/><p:defaultTextStyle/></p:presentation>`)
	p.XML("ppt/_rels/presentation.xml.rels", "", ooxml.Rels(refs...))
	p.XML("ppt/presProps.xml", prefix+"presProps+xml", `<p:presentationPr `+ns+`/>`)
	return p.Bytes()
}

func master(p *ooxml.Package) {
	p.XML("ppt/slideMasters/slideMaster1.xml", prefix+"slideMaster+xml", `<p:sldMaster `+ns+`><p:cSld name="OmniX">`+tree+`</p:spTree></p:cSld>`+colors+`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst><p:txStyles><p:titleStyle/><p:bodyStyle/><p:otherStyle/></p:txStyles></p:sldMaster>`)
	p.XML("ppt/slideMasters/_rels/slideMaster1.xml.rels", "", ooxml.Rels(rel("slideLayout", "../slideLayouts/slideLayout1.xml"), rel("theme", "../theme/theme1.xml")))
	p.XML("ppt/slideLayouts/slideLayout1.xml", prefix+"slideLayout+xml", `<p:sldLayout `+ns+` type="blank" preserve="1"><p:cSld name="Blank">`+tree+`</p:spTree></p:cSld>`+inherit+`</p:sldLayout>`)
	p.XML("ppt/slideLayouts/_rels/slideLayout1.xml.rels", "", ooxml.Rels(rel("slideMaster", "../slideMasters/slideMaster1.xml")))
	p.XML("ppt/notesMasters/notesMaster1.xml", prefix+"notesMaster+xml", `<p:notesMaster `+ns+`><p:cSld>`+tree+`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Notes"/><p:cNvSpPr/><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr><a:xfrm><a:off x="457200" y="4000500"/><a:ext cx="5943600" cy="4572000"/></a:xfrm></p:spPr><p:txBody><a:bodyPr/><a:lstStyle/><a:p/></p:txBody></p:sp></p:spTree></p:cSld>`+colors+`</p:notesMaster>`)
	p.XML("ppt/notesMasters/_rels/notesMaster1.xml.rels", "", ooxml.Rels(rel("theme", "../theme/theme1.xml")))
	const fill = `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	const font = `<a:latin typeface="Arial"/><a:ea typeface="PingFang SC"/><a:cs typeface="Arial"/>`
	const effect = `<a:effectStyle><a:effectLst/></a:effectStyle>`
	const line = `<a:ln w="12700">` + fill + `<a:prstDash val="solid"/></a:ln>`
	p.XML("ppt/theme/theme1.xml", "application/vnd.openxmlformats-officedocument.theme+xml", `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Tide"><a:themeElements>
<a:clrScheme name="Tide"><a:dk1><a:srgbClr val="0D302F"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="174F4A"/></a:dk2><a:lt2><a:srgbClr val="F5F6F0"/></a:lt2><a:accent1><a:srgbClr val="08766E"/></a:accent1><a:accent2><a:srgbClr val="E86539"/></a:accent2><a:accent3><a:srgbClr val="B9E6DA"/></a:accent3><a:accent4><a:srgbClr val="137E9D"/></a:accent4><a:accent5><a:srgbClr val="B7D581"/></a:accent5><a:accent6><a:srgbClr val="F5C578"/></a:accent6><a:hlink><a:srgbClr val="006787"/></a:hlink><a:folHlink><a:srgbClr val="6D4876"/></a:folHlink></a:clrScheme>
<a:fontScheme name="Tide"><a:majorFont>`+font+`</a:majorFont><a:minorFont>`+font+`</a:minorFont></a:fontScheme><a:fmtScheme name="Tide"><a:fillStyleLst>`+fill+fill+fill+`</a:fillStyleLst><a:lnStyleLst>`+line+line+line+`</a:lnStyleLst><a:effectStyleLst>`+effect+effect+effect+`</a:effectStyleLst><a:bgFillStyleLst>`+fill+fill+fill+`</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`)
}

func addNotes(p *ooxml.Package, n int, notes []string) error {
	var b strings.Builder
	for _, s := range notes {
		if len(s) > 8192 || b.Len() > 128<<10 {
			return errors.New("notes too long")
		}
		for _, line := range strings.Split(s, "\n") {
			fmt.Fprintf(&b, `<a:p><a:r><a:rPr lang="en-US" sz="1200"/><a:t>%s</a:t></a:r></a:p>`, ooxml.Escape(line))
		}
	}
	if b.Len() == 0 {
		b.WriteString("<a:p/>")
	}
	p.XML(fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", n), prefix+"notesSlide+xml", `<p:notes `+ns+`><p:cSld>`+tree+`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Notes"/><p:cNvSpPr/><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>`+b.String()+`</p:txBody></p:sp></p:spTree></p:cSld>`+inherit+`</p:notes>`)
	p.XML(fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", n), "", ooxml.Rels(rel("notesMaster", "../notesMasters/notesMaster1.xml"), rel("slide", fmt.Sprintf("../slides/slide%d.xml", n))))
	return nil
}

package deck

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/herlanai/omnix/data"
	"github.com/herlanai/omnix/internal/ooxml"
)

const chartNS = "http://schemas.openxmlformats.org/drawingml/2006/chart"

func chartFont(size int, bold bool) string {
	return fmt.Sprintf(`<c:txPr><a:bodyPr/><a:lstStyle/><a:p><a:pPr><a:defRPr sz="%d" b="%t"><a:solidFill><a:srgbClr val="0D302F"/></a:solidFill><a:latin typeface="Arial"/><a:ea typeface="PingFang SC"/></a:defRPr></a:pPr><a:endParaRPr lang="en-US"/></a:p></c:txPr>`, size*100, bold)
}

func (c *canvas) chart(p *ooxml.Package, n, top int, r data.Report) error {
	count := len(r.Groups)
	if count == 0 || count > 10 {
		return errors.New("use 1..10 groups for an editable chart")
	}
	workbook, err := r.Workbook()
	if err != nil {
		return err
	}
	var labels, values strings.Builder
	for i, v := range r.Groups {
		if strings.TrimSpace(v.Label) == "" || lines(v.Label, 290, 16) > 1 {
			return fmt.Errorf("chart label %d is blank or too long", i+1)
		}
		fmt.Fprintf(&labels, `<c:pt idx="%d"><c:v>%s</c:v></c:pt>`, i, ooxml.Escape(v.Label))
		fmt.Fprintf(&values, `<c:pt idx="%d"><c:v>%s</c:v></c:pt>`, i, strconv.FormatFloat(v.Value, 'g', -1, 64))
	}
	var xml strings.Builder
	fmt.Fprintf(&xml, `<c:chartSpace xmlns:c="%s" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="%s"><c:lang val="en-US"/><c:chart><c:autoTitleDeleted val="1"/><c:plotArea><c:layout/><c:barChart><c:barDir val="bar"/><c:grouping val="clustered"/><c:varyColors val="0"/>
<c:ser><c:idx val="0"/><c:order val="0"/><c:tx><c:v>%s</c:v></c:tx><c:spPr><a:solidFill><a:srgbClr val="08766E"/></a:solidFill><a:ln><a:noFill/></a:ln></c:spPr><c:invertIfNegative val="0"/>
<c:cat><c:strRef><c:f>Data!$A$2:$A$%d</c:f><c:strCache><c:ptCount val="%d"/>%s</c:strCache></c:strRef></c:cat>
<c:val><c:numRef><c:f>Data!$B$2:$B$%d</c:f><c:numCache><c:formatCode>General</c:formatCode><c:ptCount val="%d"/>%s</c:numCache></c:numRef></c:val></c:ser>
<c:dLbls><c:numFmt formatCode="General" sourceLinked="0"/>%s<c:dLblPos val="outEnd"/><c:showLegendKey val="0"/><c:showVal val="1"/><c:showCatName val="0"/><c:showSerName val="0"/><c:showPercent val="0"/><c:showBubbleSize val="0"/></c:dLbls><c:gapWidth val="85"/><c:axId val="1"/><c:axId val="2"/></c:barChart>
<c:catAx><c:axId val="1"/><c:scaling><c:orientation val="maxMin"/></c:scaling><c:delete val="0"/><c:axPos val="l"/><c:majorTickMark val="none"/><c:minorTickMark val="none"/><c:tickLblPos val="low"/><c:spPr><a:ln><a:noFill/></a:ln></c:spPr>%s<c:crossAx val="2"/><c:crosses val="autoZero"/><c:lblAlgn val="ctr"/><c:lblOffset val="100"/><c:tickLblSkip val="1"/></c:catAx>
<c:valAx><c:axId val="2"/><c:scaling><c:orientation val="minMax"/></c:scaling><c:delete val="1"/><c:axPos val="b"/><c:majorTickMark val="none"/><c:minorTickMark val="none"/><c:tickLblPos val="none"/><c:crossAx val="1"/><c:crosses val="max"/><c:crossBetween val="between"/></c:valAx>
</c:plotArea><c:plotVisOnly val="1"/><c:dispBlanksAs val="gap"/></c:chart><c:spPr><a:noFill/><a:ln><a:noFill/></a:ln></c:spPr><c:externalData r:id="rId1"><c:autoUpdate val="0"/></c:externalData></c:chartSpace>`,
		chartNS, ooxml.R, ooxml.Escape(r.Query.Op+" "+r.Query.Column), count+1, count, labels.String(), count+1, count, values.String(), chartFont(16, true), chartFont(16, false))
	p.XML(fmt.Sprintf("ppt/charts/chart%d.xml", n), "application/vnd.openxmlformats-officedocument.drawingml.chart+xml", xml.String())
	filename := fmt.Sprintf("embeddings/Data%d.xlsx", n)
	p.Add("ppt/"+filename, data.WorkbookMIME, workbook)
	p.XML(fmt.Sprintf("ppt/charts/_rels/chart%d.xml.rels", n), "", ooxml.Rels(rel("package", "../"+filename)))
	c.id++
	fmt.Fprintf(c, `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="%d" name="Data chart"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr><p:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm><a:graphic><a:graphicData uri="%s"><c:chart xmlns:c="%s" r:id="rId3"/></a:graphicData></a:graphic></p:graphicFrame>`, c.id, 52*pt, top*pt, 846*pt, (506-top)*pt, chartNS, chartNS)
	return nil
}

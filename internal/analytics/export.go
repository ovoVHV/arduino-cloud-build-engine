package analytics

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// ExportSheet represents one tabular dataset for CSV or multi-sheet XLSX export.
type ExportSheet struct {
	Name    string
	Headers []string
	Rows    [][]string
}

// SanitizeSpreadsheetCell prevents CSV/Excel formula injection (OWASP CSV Injection).
// Any cell starting with '=', '+', '-', '@', '\t', or '\r' is prefixed with a single quote.
func SanitizeSpreadsheetCell(v string) string {
	v = strings.ReplaceAll(v, "\x00", "")
	if v == "" {
		return ""
	}
	trimmed := strings.TrimLeft(v, " ")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			// Allow purely numeric negative numbers like "-12.5" without quoting
			if trimmed[0] == '-' && isPureNumber(trimmed) {
				return v
			}
			return "'" + v
		}
	}
	return v
}

func isPureNumber(s string) bool {
	if len(s) < 2 {
		return false
	}
	dot := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '.' && !dot {
			dot = true
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// WriteCSV writes UTF-8 BOM + RFC4180 CSV with formula-injection protection so Windows Excel opens Chinese cleanly.
func WriteCSV(w io.Writer, sheet ExportSheet) error {
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	hdrs := make([]string, len(sheet.Headers))
	for i, h := range sheet.Headers {
		hdrs[i] = SanitizeSpreadsheetCell(h)
	}
	if err := cw.Write(hdrs); err != nil {
		return err
	}
	for _, row := range sheet.Rows {
		safe := make([]string, len(row))
		for i, c := range row {
			safe[i] = SanitizeSpreadsheetCell(c)
		}
		if err := cw.Write(safe); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// WriteXLSX builds a genuine standards-compliant OOXML .xlsx workbook with zero external dependencies,
// compatible with Microsoft Excel, WPS Office, LibreOffice Calc, and Google Sheets.
func WriteXLSX(w io.Writer, sheets []ExportSheet) error {
	if len(sheets) == 0 {
		sheets = []ExportSheet{{Name: "Empty", Headers: []string{"提示"}, Rows: [][]string{{"暂无数据"}}}}
	}
	zw := zip.NewWriter(w)

	addFile := func(name string, body []byte) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(body)
		return err
	}

	// Sanitize sheet names (Excel max 31 chars, no []:*?/\ )
	cleanName := func(raw string, idx int) string {
		r := strings.NewReplacer("[", "", "]", "", ":", "", "*", "", "?", "", "/", "_", "\\", "_")
		n := strings.TrimSpace(r.Replace(raw))
		if n == "" {
			n = fmt.Sprintf("Sheet%d", idx+1)
		}
		runes := []rune(n)
		if len(runes) > 31 {
			n = string(runes[:31])
		}
		return n
	}

	// 1. [Content_Types].xml
	var ct bytes.Buffer
	ct.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	ct.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	ct.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	ct.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	ct.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	ct.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	for i := range sheets {
		fmt.Fprintf(&ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	ct.WriteString(`</Types>`)
	if err := addFile("[Content_Types].xml", ct.Bytes()); err != nil {
		return err
	}

	// 2. _rels/.rels
	if err := addFile("_rels/.rels", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>`+
		`</Relationships>`)); err != nil {
		return err
	}

	// 3. xl/styles.xml (bold header fill + clean cell borders)
	if err := addFile("xl/styles.xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+
		`<fonts count="2">`+
		`<font><sz val="11"/><name val="Microsoft YaHei"/></font>`+
		`<font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Microsoft YaHei"/></font>`+
		`</fonts>`+
		`<fills count="3">`+
		`<fill><patternFill patternType="none"/></fill>`+
		`<fill><patternFill patternType="gray125"/></fill>`+
		`<fill><patternFill patternType="solid"><fgColor rgb="FF1E3A5F"/><bgColor indexed="64"/></patternFill></fill>`+
		`</fills>`+
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>`+
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>`+
		`<cellXfs count="2">`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>`+
		`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/>`+
		`</cellXfs>`+
		`</styleSheet>`)); err != nil {
		return err
	}

	// 4. xl/workbook.xml & xl/_rels/workbook.xml.rels
	var wb, wbrels bytes.Buffer
	wb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	wb.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	wbrels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	wbrels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	wbrels.WriteString(`<Relationship Id="rIdStyles" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`)
	for i, sh := range sheets {
		name := xmlEscape(cleanName(sh.Name, i))
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, name, i+1, i+1)
		fmt.Fprintf(&wbrels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	wb.WriteString(`</sheets></workbook>`)
	wbrels.WriteString(`</Relationships>`)
	if err := addFile("xl/workbook.xml", wb.Bytes()); err != nil {
		return err
	}
	if err := addFile("xl/_rels/workbook.xml.rels", wbrels.Bytes()); err != nil {
		return err
	}

	// 5. Worksheets using inline strings (zero sharedStrings complexity, 100% Excel/WPS compatible)
	for idx, sh := range sheets {
		var sb bytes.Buffer
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
		sb.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)

		writeRow := func(rowNum int, cells []string, style int) {
			fmt.Fprintf(&sb, `<row r="%d">`, rowNum)
			for cIdx, raw := range cells {
				ref := fmt.Sprintf("%s%d", xlsxColName(cIdx), rowNum)
				val := SanitizeSpreadsheetCell(raw)
				if style > 0 {
					fmt.Fprintf(&sb, `<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, xmlEscape(val))
				} else {
					fmt.Fprintf(&sb, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, xmlEscape(val))
				}
			}
			sb.WriteString(`</row>`)
		}

		writeRow(1, sh.Headers, 1)
		for rIdx, row := range sh.Rows {
			writeRow(rIdx+2, row, 0)
		}
		sb.WriteString(`</sheetData></worksheet>`)
		if err := addFile(fmt.Sprintf("xl/worksheets/sheet%d.xml", idx+1), sb.Bytes()); err != nil {
			return err
		}
	}

	return zw.Close()
}

func xlsxColName(idx int) string {
	var b []byte
	for idx >= 0 {
		b = append([]byte{byte('A' + idx%26)}, b...)
		idx = idx/26 - 1
	}
	return string(b)
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// BuildExportSheets generates clean tabular datasets for any requested operations module.
func (s *Store) BuildExportSheets(ctx context.Context, module string, dr DateRange, tf TrafficFilterMode) ([]ExportSheet, error) {
	module = strings.ToLower(strings.TrimSpace(module))
	var sheets []ExportSheet

	addOverview := func() error {
		ov, err := s.QueryOverview(ctx, dr, "previous", tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(ov.Trend))
		for _, pt := range ov.Trend {
			rows = append(rows, []string{
				pt.Day, pt.Label, fmt.Sprintf("%d", pt.UV), fmt.Sprintf("%d", pt.PV),
				fmt.Sprintf("%d", pt.NewUsers), fmt.Sprintf("%d", pt.ReturningUsers),
				fmt.Sprintf("%d", pt.Builds), fmt.Sprintf("%d", pt.BuildSuccesses), fmt.Sprintf("%d", pt.BuildFailures),
				fmt.Sprintf("%d", pt.Downloads), fmt.Sprintf("%d", pt.FlashSuccesses), fmt.Sprintf("%d", pt.P95CompileMS),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "经营总览趋势",
			Headers: []string{"日期(北京时间)", "时段", "访问UV", "页面PV", "新增用户", "回访用户", "编译总次", "编译成功", "编译失败", "固件下载", "烧录成功", "P95编译(ms)"},
			Rows:    rows,
		})
		return nil
	}

	addGrowth := func() error {
		gr, err := s.QueryGrowth(ctx, dr, tf)
		if err != nil {
			return err
		}
		fmtOpt := func(p *float64) string {
			if p == nil {
				return "未满观察期"
			}
			return fmt.Sprintf("%.1f%%", *p)
		}
		rows := make([][]string, 0, len(gr.Cohorts))
		for _, c := range gr.Cohorts {
			rows = append(rows, []string{
				c.CohortDay, fmt.Sprintf("%d", c.CohortSize),
				fmt.Sprintf("%d", c.D1Users), fmtOpt(c.D1Pct),
				fmt.Sprintf("%d", c.D7Users), fmtOpt(c.D7Pct),
				fmt.Sprintf("%d", c.D30Users), fmtOpt(c.D30Pct),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "用户留存分组",
			Headers: []string{"首访日期(北京)", "新增访客数", "次日留存数", "次日留存率", "7日留存数", "7日留存率", "30日留存数", "30日留存率"},
			Rows:    rows,
		})
		return nil
	}

	addSources := func() error {
		src, err := s.QuerySources(ctx, dr, tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(src.Channels))
		for _, c := range src.Channels {
			rows = append(rows, []string{
				c.Label, c.Channel, fmt.Sprintf("%d", c.Visitors), fmt.Sprintf("%.1f%%", c.SharePct),
				fmt.Sprintf("%d", c.Sessions), fmt.Sprintf("%d", c.Builders), fmt.Sprintf("%.1f%%", c.ConversionPct),
				fmt.Sprintf("%d", c.Builds), fmt.Sprintf("%d", c.Downloads), fmt.Sprintf("%d", c.FlashSuccesses),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "流量来源渠道",
			Headers: []string{"渠道名称", "渠道编码", "访客UV", "占比", "会话数", "编译访客", "编译转化率", "编译次数", "下载次数", "烧录成功"},
			Rows:    rows,
		})
		return nil
	}

	addDevices := func() error {
		dev, err := s.QueryDevices(ctx, dr, tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(dev.OSFamilies)+len(dev.Browsers))
		for _, o := range dev.OSFamilies {
			rows = append(rows, []string{"操作系统", o.Label, fmt.Sprintf("%d", o.Visitors), fmt.Sprintf("%.1f%%", o.SharePct), fmt.Sprintf("%d", o.Builds), fmt.Sprintf("%.1f%%", o.BuildSuccessRate), fmt.Sprintf("%d", o.FlashSuccesses), fmt.Sprintf("%.1f%%", o.FlashSuccessRate)})
		}
		for _, b := range dev.Browsers {
			rows = append(rows, []string{"浏览器", b.Label, fmt.Sprintf("%d", b.Visitors), fmt.Sprintf("%.1f%%", b.SharePct), fmt.Sprintf("%d", b.Builds), fmt.Sprintf("%.1f%%", b.BuildSuccessRate), fmt.Sprintf("%d", b.FlashSuccesses), fmt.Sprintf("%.1f%%", b.FlashSuccessRate)})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "用户设备画像",
			Headers: []string{"维度", "名称", "访客UV", "占比", "编译次数", "编译成功率", "烧录成功", "烧录成功率"},
			Rows:    rows,
		})
		return nil
	}

	addBoards := func() error {
		bd, err := s.QueryBoards(ctx, dr, tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(bd.Boards))
		for _, b := range bd.Boards {
			rows = append(rows, []string{
				b.BoardName, b.BaseFQBN, b.ArchPool, fmt.Sprintf("%d", b.UniqueUsers),
				fmt.Sprintf("%d", b.Builds), fmt.Sprintf("%.1f%%", b.SuccessRate), fmt.Sprintf("%.1f%%", b.CacheHitRate),
				fmt.Sprintf("%d", b.P50CompileMS), fmt.Sprintf("%d", b.P95CompileMS), fmt.Sprintf("%.1f%%", b.SplitLinkPct),
				fmt.Sprintf("%d", b.FlashSuccesses), fmt.Sprintf("%.1f%%", b.FlashSuccessRate),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "开发板分析",
			Headers: []string{"开发板", "FQBN", "架构池", "独立用户", "编译次数", "成功率", "缓存命中率", "P50(ms)", "P95(ms)", "Split-Link占比", "烧录成功", "烧录成功率"},
			Rows:    rows,
		})
		return nil
	}

	addLibraries := func() error {
		lb, err := s.QueryLibraries(ctx, dr, tf, "all", "")
		if err != nil {
			return err
		}
		topRows := make([][]string, 0, len(lb.TopLibraries))
		for _, l := range lb.TopLibraries {
			topRows = append(topRows, []string{l.Library, fmt.Sprintf("%d", l.Builds), fmt.Sprintf("%d", l.UniqueUsers), fmt.Sprintf("%.1f%%", l.SuccessRate)})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "热门库排行",
			Headers: []string{"库名", "编译使用次数", "独立用户数", "编译成功率"},
			Rows:    topRows,
		})
		missRows := make([][]string, 0, len(lb.MissingHeaders))
		for _, m := range lb.MissingHeaders {
			missRows = append(missRows, []string{
				m.Header, m.CategoryLabel, fmt.Sprintf("%d", m.TotalFailures), fmt.Sprintf("%d", m.UniqueUsers),
				fmt.Sprintf("%d", m.UniqueBuilds), strings.Join(m.AffectedBoards, "; "), m.LastSeen,
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "缺失头文件排行",
			Headers: []string{"缺失头文件", "诊断归类", "总失败次数", "独立受影响用户", "独立构建指纹数", "涉及板卡", "最近出现"},
			Rows:    missRows,
		})
		return nil
	}

	addFunnel := func() error {
		fn, err := s.QueryFunnel(ctx, dr, tf)
		if err != nil {
			return err
		}
		allStages := append(append([]FunnelStageRow{}, fn.MainStages...), fn.DownloadBranch...)
		allStages = append(allStages, fn.FlashBranch...)
		rows := make([][]string, 0, len(allStages))
		for _, st := range allStages {
			rows = append(rows, []string{st.PathGroup, st.Label, fmt.Sprintf("%d", st.Users), fmt.Sprintf("%.1f%%", st.StepConvPct), fmt.Sprintf("%.1f%%", st.OverallConvPct), fmt.Sprintf("%.1f%%", st.DropOffPct)})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "转化漏斗",
			Headers: []string{"路径分组", "阶段名称", "独立访客数", "步间转化率", "总体转化率", "流失率"},
			Rows:    rows,
		})
		return nil
	}

	addSurveyDemand := func() error {
		sd, err := s.QuerySurveyAndDemand(ctx, "all", "", "all")
		if err != nil {
			return err
		}
		sRows := make([][]string, 0, len(sd.Surveys))
		for _, it := range sd.Surveys {
			sRows = append(sRows, []string{
				fmt.Sprintf("%d", it.ID), it.CreatedAt, fmt.Sprintf("%d", it.Rating), it.DeviceType, it.OSFamily,
				it.UseCase, it.BoardModel, it.WantBlocks, it.WantSimulator, it.Suggestion, it.Status, it.Priority, it.AdminNotes,
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "问卷反馈",
			Headers: []string{"ID", "提交时间", "评分", "设备", "系统", "场景", "定制板卡", "积木需求", "仿真需求", "建议", "状态", "优先级", "备注"},
			Rows:    sRows,
		})
		dRows := make([][]string, 0, len(sd.Demands))
		for _, d := range sd.Demands {
			dRows = append(dRows, []string{
				fmt.Sprintf("%d", d.ID), d.Title, d.DemandType, d.Status, d.Priority,
				fmt.Sprintf("%.1f", d.PriorityScore), fmt.Sprintf("%d", d.AffectedUsers), fmt.Sprintf("%d", d.VotesCount),
				fmt.Sprintf("%d", d.CommercialImpact), fmt.Sprintf("%d", d.EffortScore), d.AdminNotes,
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "产品需求池",
			Headers: []string{"ID", "需求标题", "类型", "状态", "优先级", "透明排序分", "受影响用户", "提及次数", "商业价值(1-5)", "开发成本(1-5)", "备注"},
			Rows:    dRows,
		})
		return nil
	}

	addCommercial := func() error {
		cm, err := s.QueryCommercial(ctx, dr, tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(cm.RealData.BoardCosts))
		for _, b := range cm.RealData.BoardCosts {
			rows = append(rows, []string{
				b.BoardName, fmt.Sprintf("%d", b.Builds), fmt.Sprintf("%d", b.ColdBuilds), fmt.Sprintf("%d", b.CacheHits),
				fmt.Sprintf("%.1f", b.ComputeSec), fmt.Sprintf("%.1f%%", b.ComputeShare),
				fmt.Sprintf("%.2f", b.EstCostCNY), fmt.Sprintf("%.2f", b.AvgCostCNY),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "板卡算力成本分析",
			Headers: []string{"开发板", "编译总次", "冷编次数", "缓存命中", "算力耗时(秒)", "算力占比", "分摊成本(元)", "单次估算(元)"},
			Rows:    rows,
		})
		return nil
	}

	addSysOps := func() error {
		so, err := s.QuerySysOpsHistory(ctx, dr, tf)
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(so.GCRuns))
		for _, g := range so.GCRuns {
			rows = append(rows, []string{
				g.RanAt, g.Source, fmt.Sprintf("%v", g.DryRun), fmt.Sprintf("%d", g.JobsDeleted),
				fmt.Sprintf("%d", g.CacheDeleted), fmt.Sprintf("%d", g.EventsDeleted), fmt.Sprintf("%d", g.SessionsDeleted),
				fmt.Sprintf("%d", g.BytesReclaimed), fmt.Sprintf("%d", g.DurationMS), g.Notes,
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "GC自动回收记录",
			Headers: []string{"执行时间", "来源", "演练模式", "清理任务", "清理缓存", "清理事件", "清理会话", "回收字节", "耗时(ms)", "备注"},
			Rows:    rows,
		})
		return nil
	}

	addBuilds := func() error {
		ba, err := s.QueryBuildAudit(ctx, dr, tf, BuildAuditFilter{Limit: 200})
		if err != nil {
			return err
		}
		rows := make([][]string, 0, len(ba.Builds))
		for _, b := range ba.Builds {
			rows = append(rows, []string{
				b.CreatedAt, b.JobID, b.TrafficLabel, b.TrafficClass, b.BoardName, b.CoreVersion,
				b.Status, b.LinkModeLabel, b.PCHLabel, fmt.Sprintf("%d", b.CompileMS), fmt.Sprintf("%d", b.QueueMS),
				fmt.Sprintf("%d", b.E2EMS), fmt.Sprintf("%v", b.NoCache), fmt.Sprintf("%v", b.Downloaded),
				fmt.Sprintf("%v", b.FlashSucceeded), strings.Join(b.Libraries, "; "), b.FailureLabel, b.MissingHeader,
				b.VisitorShort, fmt.Sprintf("%s/%s/%s", b.DeviceType, b.OSFamily, b.BrowserFamily),
			})
		}
		sheets = append(sheets, ExportSheet{
			Name:    "编译与AI审计明细",
			Headers: []string{"时间(北京)", "任务ID", "流量分类", "分类码", "开发板", "内核", "状态", "加速路径", "PCH", "编译ms", "排队ms", "端到端ms", "强制重编", "已下载", "已烧录", "使用库", "失败归类", "缺失头文件", "访客ID", "设备环境"},
			Rows:    rows,
		})
		return nil
	}

	switch module {
	case "overview":
		if err := addOverview(); err != nil {
			return nil, err
		}
	case "builds":
		if err := addBuilds(); err != nil {
			return nil, err
		}
	case "growth":
		if err := addGrowth(); err != nil {
			return nil, err
		}
	case "sources":
		if err := addSources(); err != nil {
			return nil, err
		}
	case "devices":
		if err := addDevices(); err != nil {
			return nil, err
		}
	case "boards":
		if err := addBoards(); err != nil {
			return nil, err
		}
	case "libraries":
		if err := addLibraries(); err != nil {
			return nil, err
		}
	case "funnel":
		if err := addFunnel(); err != nil {
			return nil, err
		}
	case "surveys", "demands":
		if err := addSurveyDemand(); err != nil {
			return nil, err
		}
	case "commercial":
		if err := addCommercial(); err != nil {
			return nil, err
		}
	case "sysops":
		if err := addSysOps(); err != nil {
			return nil, err
		}
	default:
		// Full comprehensive multi-sheet report
		for _, fn := range []func() error{addOverview, addBuilds, addGrowth, addSources, addDevices, addBoards, addLibraries, addFunnel, addSurveyDemand, addCommercial, addSysOps} {
			if err := fn(); err != nil {
				return nil, err
			}
		}
	}
	return sheets, nil
}

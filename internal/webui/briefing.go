package webui

import (
	"html/template"
	"io"

	"languagerelay/internal/notebook"
	"languagerelay/internal/replay"
)

type Briefing struct {
	Report      replay.Report
	SHA256      string
	Notes       []notebook.Note
	Withdrawals []notebook.Withdrawal
}

func readableStatus(value string) string {
	switch value {
	case replay.Covered:
		return "译语已达标"
	case replay.Late:
		return "译通但超时"
	case replay.Broken:
		return "存在断点"
	case replay.Missing:
		return "尚未观察到"
	default:
		return value
	}
}

func faultLabel(code string) string {
	switch code {
	case replay.OutputWithdrawn:
		return "该译台输出已被手记撤回"
	case "upstream_unobserved":
		return "当前看不到上游输出"
	case "different_original":
		return "上游来自其他原讲段"
	case "cyclic_reference":
		return "交接形成循环"
	case "upstream_language_mismatch":
		return "上游语种与接听方向不符"
	case "beyond_two_hops":
		return "交接超过两跳"
	case "original_language_mismatch":
		return "首跳与原讲语种不符"
	case "heard_before_ready":
		return "在上游可听前接听"
	case "voiced_before_heard":
		return "在接听前译出"
	case "direction_not_covered":
		return "译台未许可该方向"
	case "unknown_booth":
		return "档案没有该译台"
	case "outside_coverage":
		return "译出未落在许可窗口"
	default:
		return code
	}
}

func noteState(value string) string {
	if value == "resolved" {
		return "已复核"
	}
	return "待复核"
}

var printable = template.Must(template.New("briefing.html").Funcs(template.FuncMap{
	"status": readableStatus, "noteState": noteState, "faultLabel": faultLabel,
}).ParseFS(files, "pages/briefing.html"))

func PrintBriefing(w io.Writer, doc Briefing) error {
	return printable.Execute(w, doc)
}

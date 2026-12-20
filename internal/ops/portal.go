package ops

import (
	_ "embed"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
)

//go:embed portal.html
var portalPages string

var statusNames = map[string]string{"pending": "待处理", "reviewing": "验证中", "supported": "已支持", "declined": "暂不支持"}

type AdminData struct {
	Path, User, Search, Filter, Prev, Next string
	Counts                                 jobs.RequestCounts
	Requests                               []jobs.LibraryRequest
	Issues                                 []jobs.BuildFailure
	Hints                                  []headerHint
	Days                                   int
	Saved, Conflict                        bool
}

type headerHint struct {
	Board, Header, Advice string
	Count                 int
}

func loginPage(w http.ResponseWriter, code int, message, next string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = dashboard.ExecuteTemplate(w, "login", struct{ Message, Next string }{message, nextPage(next)})
}

func filters(v url.Values) (string, string, int) {
	status := v.Get("status")
	if statusNames[status] == "" {
		status = ""
	}
	query := strings.TrimSpace(v.Get("q"))
	if len(query) > 360 {
		query = ""
	}
	page, err := strconv.Atoi(v.Get("page"))
	if err != nil || page < 1 || page > 100000 {
		page = 1
	}
	return status, query, page
}

func requestURL(status, q string, page int) string {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if status != "" {
		v.Set("status", status)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	return "/ops/requests?" + v.Encode()
}

func (p *portal) update(w http.ResponseWriter, r *http.Request) {
	form := r.PostForm
	id, err := strconv.ParseInt(form.Get("id"), 10, 64)
	from, to := form.Get("previous"), form.Get("new_status")
	if err != nil || id <= 0 || statusNames[from] == "" || statusNames[to] == "" {
		http.Error(w, "申请或状态无效", 400)
		return
	}
	ok, err := p.repo.UpdateRequestStatus(r.Context(), id, from, to)
	if err != nil {
		unavailable(w)
		return
	}
	status, q, page := filters(r.URL.Query())
	result := "saved"
	if !ok {
		result = "conflict"
	}
	http.Redirect(w, r, requestURL(status, q, page)+"&result="+result, 303)
}

func describe(f *jobs.BuildFailure) {
	switch {
	case f.Header == "esp_camera.h" && (f.Board == "esp32:esp32:esp32c3" || f.Board == "esp32:esp32:esp32c5" || f.Board == "esp32:esp32:esp32c6" || strings.HasPrefix(f.Board, "arduino:avr:")):
		f.Category = "板卡不兼容"
		f.Advice = "所选板卡不含该摄像头驱动，请核对型号，可用 ESP32-S3。"
	case f.Header == "WiFi.h" && strings.HasPrefix(f.Board, "arduino:avr:"):
		f.Category = "需核对硬件"
		f.Advice = "请确认使用的是外接 WiFi 模块还是 ESP32，再选择对应库。"
	case f.Header != "":
		f.Category = "缺少头文件"
		f.Advice = "核对库名、依赖版本、文件名大小写及所选板卡。"
	case f.Category == "runtime":
		f.Category = "运行环境"
		f.Advice = "检查 Worker、编译资源与产物存储。"
	case f.Category == "timeout":
		f.Category = "超时"
		f.Advice = "核对编译耗时和服务器负载。"
	case f.Category == "link":
		f.Category = "链接错误"
		f.Advice = "检查函数实现、库依赖及链接选项。"
	case f.Category == "compile":
		f.Category = "编译错误"
		f.Advice = "检查代码语法、函数签名及库版本。"
	default:
		f.Category = "待排查"
		f.Advice = "请按任务编号核对服务端记录。"
	}
}

func (p *portal) render(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := p.monitor.snapshot(ctx)
	if err != nil {
		unavailable(w)
		return
	}
	v.User = p.user
	v.Path = r.URL.Path
	v.Counts, err = p.repo.RequestCounts(ctx)
	if err != nil {
		unavailable(w)
		return
	}
	q := r.URL.Query()
	if v.Path == "/ops/requests" {
		var page int
		v.Filter, v.Search, page = filters(q)
		v.Saved = q.Get("result") == "saved"
		v.Conflict = q.Get("result") == "conflict"
		v.Requests, err = p.repo.OpsRequests(ctx, v.Filter, v.Search, (page-1)*20)
		if err != nil {
			unavailable(w)
			return
		}
		if page > 1 {
			v.Prev = requestURL(v.Filter, v.Search, page-1)
		}
		if len(v.Requests) > 20 {
			v.Next = requestURL(v.Filter, v.Search, page+1)
			v.Requests = v.Requests[:20]
		}
	}
	if v.Path == "/ops/failures" || v.Path == "/ops/requests" || v.Path == "/ops/" {
		v.Days = 1
		if v.Path == "/ops/requests" || v.Path == "/ops/failures" && q.Get("days") == "7" {
			v.Days = 7
		}
		v.Issues, err = p.repo.OpsFailures(ctx, v.Days)
		if err != nil {
			unavailable(w)
			return
		}
		groups := map[[2]string]int{}
		for i := range v.Issues {
			f := &v.Issues[i]
			describe(f)
			if f.Header == "" {
				continue
			}
			key := [2]string{f.Header, f.Board}
			j, ok := groups[key]
			if !ok {
				j = len(v.Hints)
				groups[key] = j
				v.Hints = append(v.Hints, headerHint{Board: f.Board, Header: f.Header, Advice: f.Advice})
			}
			v.Hints[j].Count++
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashboard.Execute(w, v)
}

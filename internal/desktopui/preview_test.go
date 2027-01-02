package desktopui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mockJS stands in for the app's bound functions, so the pages can be
// looked at in a browser. Used only by TestWritePreviews.
const mockJS = `<script>
const now = new Date().toISOString();
const MOCK = {gateway_up:true, os:"%OS%", version:"0.1.0", open_at_login:true, setup_done:true,
 status:{ollama:{ok:true}, models:["qwen3.8:27b","gpt-oss:20b","llama3.2:3b"], default_model:"qwen3.8:27b"},
 models:[{name:"qwen3.8:27b",size_bytes:17.7e9,default:true,room:{tokens:16384,automatic:16384,chosen:0,options:[]}},{name:"gpt-oss:20b",size_bytes:13.8e9,room:{tokens:65536,automatic:65536,chosen:0,options:[{tokens:16384,fits:true},{tokens:32768,fits:true},{tokens:65536,fits:true},{tokens:131072,fits:false}]}},{name:"llama3.2:3b",size_bytes:2e9}],
 apps:[{id:"g_1",app_name:"Ledger",last_used_at:now},{id:"g_2",app_name:"Notes helper",last_used_at:null}],
 pending:[{user_code:"TULIP-42",app_name:"Ledger",replaces:true}],
 system:{system:{chip:"Intel Core i7-1165G7",memory_gb:32},
  choices:[{name:"qwen3.8:27b",tier:"Strong",size_gb:17.7,min_memory_gb:32,note:"The strongest that fits 32 GB. Tool use and long documents."},
   {name:"gpt-oss:20b",tier:"Fast",size_gb:13.8,min_memory_gb:24,note:"Quick, dependable tool use."},
   {name:"gemma4:12b",tier:"Balanced",size_gb:8,min_memory_gb:16,note:"A good all-rounder for 16 GB."},
   {name:"qwen3.5:4b",tier:"Light",size_gb:3.3,min_memory_gb:8,note:"Small and quick."}],
  recommended:{name:"qwen3.8:27b",tier:"Strong",size_gb:17.7,min_memory_gb:32,note:"The strongest that fits 32 GB. Tool use and long documents."}},
 where:[{name:"qwen3.8:27b",where:"member",member:"Laptop <b>of Sam</b>",words_per_second:9,beta:false},{name:"gpt-oss:20b",where:"here",member:"",words_per_second:6,beta:false},
  {name:"gemma4:12b",where:"together",member:"",words_per_second:5,beta:true},{name:"qwen3.5:4b",where:"none",member:"",words_per_second:0,beta:false}],
 bigger:{supported:true,ready:true,setup_mb:270,stage:"",percent:0,error:"",downloading:"",download_percent:0,in_use:"bigger/qwen4-35b-a3b",models:[
  {name:"bigger/qwen4-35b-a3b",title:"Qwen4 35B-A3B",size_bytes:36.8e9,words_per_second:19,license:"apache-2.0",installed:true},
  {name:"bigger/mistral-5-nano-95b",title:"Mistral 5 Nano 95B",size_bytes:33.1e9,words_per_second:5,license:"other",license_url:"https://example.com",installed:false}]},
 download:{active:true,model:"gemma4:12b",percent:42,status:"Downloading"},
 activity:{range:"week",total:92,job_count:4,apps:["Notes helper","Photo <b>app</b>"],bars:[{at:"2026-12-21T00:00:00Z",answers:4,jobs:0},{at:"2026-12-22T00:00:00Z",answers:12,jobs:1},{at:"2026-12-23T00:00:00Z",answers:0,jobs:0},{at:"2026-12-24T00:00:00Z",answers:9,jobs:0},{at:"2026-12-25T00:00:00Z",answers:22,jobs:1},{at:"2026-12-26T00:00:00Z",answers:15,jobs:0},{at:"2026-12-27T00:00:00Z",answers:30,jobs:2}],answers:[{app:"Notes helper",at:now,where:[{name:"Laptop <b>of Sam</b>",done:61},{name:"This computer",done:31}]}],jobs:[{id:"j1",app:"Photo <b>app</b>",name:"Holiday <b>photos</b>",state:"done",created_at:now,pieces:240,done:240,failed:0,where:[{id:"n1",name:"Laptop <b>of Sam</b>",done:180},{id:"",name:"PC",done:60}]}]},
 requests:[{id:3,app:"Notes helper",at:now,model:"gemma4:12b",question:"Summarise <b>chapter 4</b> in five points",by:"Laptop <b>of Sam</b>",times:1},{id:2,app:"Trace Chat · Sam",at:now,model:"default",question:"",by:"This computer",times:2,hidden:true}],
 jobs:[{id:"j1",owner:"g_1",name:"thumbs",state:"running",pieces:120,done:42,failed:0,seconds_left:170,computers:["Studio PC","Laptop"]},{id:"j2",name:"resize",state:"done",pieces:30,done:30,failed:0,computers:["Studio PC"]}],
 pool:{findable:true,jobs:true,self:{id:"s",name:"Studio PC",memory_gb:32,cores:16,graphics:"NVIDIA GeForce RTX 3060",graphics_gb:12,free_disk_gb:820},members:[{id:"m1",name:"Laptop <b>of Sam</b>",addr:"",added_at:now,status:{away:false,busy:1,models:["qwen3.8:27b"],memory_gb:16,cores:8,graphics:"Apple M2",gpu_cores:8,free_disk_gb:410,gpu:true,sharing:false,why:"in_use",fetching:{model:"gemma4:12b",percent:40}}}],
  rules:{share:true,only_idle:true,not_on_battery:true,max_memory_pct:75,paused_until:null}, sharing_now:{ok:false,why:"in_use"}, laptop:true, idle_known:true,
  last_answer:{by:"Laptop <b>of Sam</b>",at:now}, fallback:{asked:"qwen3.8:27b",using:"gemma4:12b"},
  join:{open:location.pathname.includes("connect"),asked:true,code:"W3P-HKT",from_name:"MacBook Air",joined:false,confirmed:false,until:null},
  phones:[{id:"p1",name:"Sam's <i>iPhone</i>",added_by:"Studio PC",added_at:now}],
  phone_pairing:{open:false,url:"",until:null,phone_name:"",code:"",allowed:false,phone_id:""}},
 approving:{seq:0,id:"",active:false,error:""},
 hello:{seq:1,id:"n1",active:false,code:"TULIP-42",error:""}};
const ok = (v) => () => Promise.resolve(v);
Object.assign(window, {te_state: ok(MOCK), te_search: ok([{title:"Qwen3-Coder-30B-A3B-Instruct",publisher:"unsloth",params_b:30.5,approx_gb:18.3,downloads:463988,fits:true,trusted:true,pull_name:"hf.co/x"}]),
 te_try: ok({model:"qwen3.8:27b", reply:"Lisbon is the capital of Portugal."}), te_linkName: ok("x"), te_closeWindow: ok(), te_setRoom: ok(), te_addApp: (n) => Promise.resolve({id:"g_1",app_name:n,address:"http://127.0.0.1:47631",key:"sk-local-example-key-shown-only-once"}), te_open: ok(), te_openWindow: ok(),
 te_around: ok({looked:true,computers:[{id:"n1",name:"Kitchen PC"}],others:[{id:"192.0.2.4",name:"Old MacBook"}]}), te_setFindable: ok(), te_stopJob: ok(), te_setJobs: ok(), te_showActivity: ok(), te_clearActivity: ok(), te_hello: ok(1), te_cancelHello: ok(), te_startAround: ok(), te_stopAround: ok(), te_approvePool: ok(1), te_cancelApprove: ok(), te_removeComputer: ok(),
 te_openPhonePairing: ok(), te_closePhonePairing: ok(), te_allowPhone: ok(), te_rejectPhone: ok(), te_removePhone: ok(), te_phoneQR: ok(""),
 te_openJoin: ok(), te_closeJoin: ok(), te_confirmJoin: ok(), te_rejectJoin: ok(), te_setRules: ok(), te_pauseSharing: ok(), te_resumeSharing: ok(),
 te_checkBigger: ok(), te_cancelBigger: ok(), te_downloadBigger: ok(), te_deleteBigger: ok()});
</script>`

func TestWritePreviews(t *testing.T) {
	dir := os.Getenv("TE_PREVIEW_DIR")
	if dir == "" {
		t.Skip("set TE_PREVIEW_DIR to write the preview pages")
	}
	for _, osName := range []string{"windows", "linux"} {
		for _, v := range []struct{ view, tab string }{{"setup", ""}, {"settings", "general"}, {"settings", "models"}, {"settings", "apps"}, {"settings", "computers"}, {"settings", "jobs"}, {"connect", ""}, {"approve", ""}, {"try", ""}} {
			page := Page(v.view, v.tab, osName)
			page = strings.Replace(page, `<div id="app"></div>`, `<div id="app"></div>`+strings.ReplaceAll(mockJS, "%OS%", osName), 1)
			page = strings.Replace(page, "default-src 'none'", "default-src 'none'; script-src 'unsafe-inline'", 1)
			name := osName + "-" + v.view + map[bool]string{true: "-" + v.tab, false: ""}[v.tab != ""] + ".html"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(page), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestComputersTabPage(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{"working as one", `"TE_TAB":"computers"`, "On your network", "Codes Match", "Wait to Be Connected"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

func TestComputersTabShowsStatusAndAnswer(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{"Last answer:", "Answering", "Away", "Ready", "Answers use ${esc(fb.using)} while ${esc(fb.asked)} is away.",
		"${esc(fb.asked)} needs more of your computers right now, so answers use ${esc(fb.using)}."} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

// The last-answer line and the model note are left out when the gateway
// sends them with parts missing.
func TestComputersTabHidesPartialNotes(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{"last && last.by ?", "fb && fb.asked && fb.using ?"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks guard %q", want)
		}
	}
}

func TestComputersTabSharesSection(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{
		"What this computer shares", "Use at most", "Share this computer with your other computers",
		"Off: this computer can still ask your other computers, but does no work for them.",
		"Only when I'm not using it", "No typing or pointer movement for a few minutes, and no full-screen app in front.",
		"On this computer, sharing waits while this is on.", "Not on battery", "% of memory",
		"Sharing now", "Waiting until you're away", "Waiting for power", "Sharing is off", "Paused", "Resume",
		"In use", "On battery", "Sharing off", "Downloading · ",
		`data-act="rule"`, `data-act="rulePct"`, `call("setRules"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

// Only the known reason codes become text, the paused time is escaped, and
// the section waits for a group.
func TestComputersTabSharesGuards(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{"memberWhy[st.why]", "esc(when)", "(p.members || []).length", "p.laptop", "p.idle_known === false"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

func TestComputersTabPhonesSection(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, want := range []string{
		"Phones and laptops", "Ask your computers from your phone or laptop, with Trace Chat.",
		"Add a Phone or Laptop…", "Added on ${esc(", "Scan this with Trace Chat on your phone.",
		"This code works once, for 5 minutes.", "Copy Link",
		"Connect this computer to Wi-Fi to add a phone or laptop.",
		"Check that <b>${esc(", "Allow", "Doesn&#39;t Match",
		" is connected. It can ask any of your computers that are awake.",
		"It will need to scan a new code to ask your computers again.",
		`data-act="allowPhone"`, `data-act="removePhone"`, `call("phoneQR"`, `call("allowPhone"`,
	} {
		if !strings.Contains(page, want) && !strings.Contains(strings.ReplaceAll(page, "Doesn't Match", "Doesn&#39;t Match"), want) {
			t.Fatalf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "? It will need to scan") {
		t.Fatal("the remove dialog repeats the question in its message")
	}
}

// Nothing ever puts the pairing link on screen as text, and the page never
// names how the link is carried.
func TestPhoneLinkNeverShown(t *testing.T) {
	page := Page("settings", "computers", "windows")
	for _, bad := range []string{"${esc(pp.url)}", "${esc(p.url)}", "${pp.url}", "TLS", "fingerprint", "certificate", "mDNS"} {
		if strings.Contains(page, bad) {
			t.Fatalf("page contains %q", bad)
		}
	}
	// The no-address case draws no QR code.
	if !strings.Contains(page, "hasAddress(") {
		t.Fatal("page does not check for an address before drawing the code")
	}
}

func TestModelsTabShowsWhereItRuns(t *testing.T) {
	page := Page("settings", "models", "windows")
	for _, want := range []string{
		"Runs on this computer", "Runs on ${esc(w.member)}", "Runs on your computers together", "Beta",
		" · about ${n} ${n === 1 ? \"word\" : \"words\"} a second",
		"Answers come at about ${esc(ui.sheet.words)} ${ui.sheet.words === 1 ? \"word\" : \"words\"} a second. Your computers share the work while their owners' settings allow it.",
		`>Use It</button>`, `data-act="sheetCancel"`, `>Cancel</button>`,
		"w.where === \"together\"",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

func TestModelsTabShowsBiggerModels(t *testing.T) {
	page := Page("settings", "models", "windows")
	for _, want := range []string{
		">Bigger models</div>", "Runs on this computer · ${biggerWords(m)}", "Check the licence before commercial use.",
		"Downloads about ${esc(b.setup_mb)} MB first.", "are the best match for ${esc(here())}.",
		"Answers come at ${biggerWords(m)}. It takes ${sizeOf(m.size_bytes)} of storage.",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
}

// The sheet and the line never name how computers are joined, and never
// call an answer slow.
func TestModelsTabWhereCopyIsPlain(t *testing.T) {
	page := Page("settings", "models", "windows")
	i := strings.Index(page, "function whereLine")
	j := strings.Index(page, "// Models too big for memory")
	k := strings.Index(page, "function tabModels")
	if i < 0 || j < i || k < j {
		t.Fatal("no whereLine or biggerSection")
	}
	// "supported" is a field of the state, not copy.
	copy := strings.ToLower(page[i:j] + strings.ReplaceAll(page[j:k], "b?.supported", ""))
	for _, bad := range []string{"slow", "tls", "certificate", "fingerprint", "pool", "port", "address", "llama", "magnitude", "gguf", "rpc", "worker", "host", "tunnel", "\u2014", "—"} {
		if strings.Contains(copy, bad) {
			t.Fatalf("copy contains %q", bad)
		}
	}
}

// This module's app has no business in it: an edition adds one through
// window.teExt (see Extension), and without it the page neither says nor
// calls anything of one.
func TestPageHasNoBusiness(t *testing.T) {
	for _, tab := range []string{"computers", "jobs", "models", "apps", "general"} {
		page := strings.ToLower(Page("settings", tab, "windows"))
		for _, bad := range []string{"business", "admin page", "invite", "openadmin", "acceptoffer", "the office"} {
			if strings.Contains(page, bad) {
				t.Fatalf("%s tab contains %q", tab, bad)
			}
		}
	}
	if _, ok := Sizes["admin"]; ok {
		t.Fatal("an admin window")
	}
}

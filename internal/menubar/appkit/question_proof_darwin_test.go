//go:build darwin && questionproof

package appkit

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The proof of the question card in the real popover: Run
// itself, its WKWebView and AppKit's key events, against a fake owner socket in
// a temporary directory. It shows a second status item and its popover, takes
// the keyboard focus and selects a Pinyin input source for some seconds, so it
// is no part of make test: it needs the build tag and a logged-in session that
// nobody uses. It puts both back and ends when a person uses the Mac. CUEJACK_PROOF_INPUT is the id of an enabled Pinyin input source
// (default: Apple's), and
// CUEJACK_PROOF_KEYS that of a Latin layout (default: ABC).
//
//	go test -tags questionproof ./internal/menubar/appkit
//
// CUEJACK_PROOF_DIR names a directory for its pictures.
func TestMain(*testing.M) {
	if err := prove(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS")
}

type proofDaemon struct {
	sync.Mutex
	status    service.Status
	questions map[string]service.Question
	answers   []service.AnswerRequest
	patches   int // settings writes
	refuse    int // the control the next answer is refused for, counted from 1; -1 for the whole answer
}

func (d *proofDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.Lock()
	defer d.Unlock()
	w.Header().Set(wire.Header, wire.Text)
	id, question := strings.CutPrefix(r.URL.Path, "/v1/questions/")
	switch {
	case r.URL.Path == "/v1/status":
		json.NewEncoder(w).Encode(d.status)
	case question && r.Method == "POST":
		var in service.AnswerRequest
		json.NewDecoder(r.Body).Decode(&in)
		d.answers = append(d.answers, in)
		if d.refuse != 0 {
			w.WriteHeader(http.StatusBadRequest)
			e := service.Error{Code: service.InvalidArgument, Message: "The answer is refused."}
			if d.refuse > 0 {
				e.Field = &service.FieldRefusal{Position: d.refuse - 1, Problem: "give another value"}
			}
			json.NewEncoder(w).Encode(e)
			d.refuse = 0
			return
		}
		id = strings.TrimSuffix(id, "/answer")
		for i, q := range d.status.Questions {
			if q.ID == id {
				d.status.Questions = append(d.status.Questions[:i:i], d.status.Questions[i+1:]...)
				break
			}
		}
		// The record of this answer: its reason says whose it is.
		json.NewEncoder(w).Encode(service.Question{ID: id, State: "pending", Action: "accept", AnsweredBy: "owner", Reason: in.Reason})
	case question:
		json.NewEncoder(w).Encode(d.questions[id])
	case r.Method == "PATCH":
		d.patches++
		fmt.Fprint(w, "{}")
	default:
		fmt.Fprint(w, "{}")
	}
}

func (d *proofDaemon) ask(id, message string, controls ...acp.Control) {
	d.Lock()
	defer d.Unlock()
	d.questions[id] = service.Question{ID: id, State: "pending", Mode: "form", Message: message, Controls: controls}
	d.status.Questions = append(d.status.Questions, service.StatusQuestion{ID: id, TaskID: "t_" + id, Mode: "form", Summary: message, Escalated: true, CreatedAt: time.Now().UTC().Format(time.RFC3339)})
}

// end withdraws every question.
func (d *proofDaemon) end() {
	d.Lock()
	defer d.Unlock()
	d.status.Questions = nil
	for id, q := range d.questions {
		q.State = "withdrawn"
		d.questions[id] = q
	}
}

func (d *proofDaemon) sent() int { d.Lock(); defer d.Unlock(); return len(d.answers) }

// mainThread runs functions on the main thread, inside Run's event loop.
type mainThread struct {
	id   objc.ID
	work chan func()
}

func newMainThread() (*mainThread, error) {
	m := &mainThread{work: make(chan func(), 1)}
	class, err := objc.RegisterClass("CuejackProofMain", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("run"), Fn: func(objc.ID, objc.SEL) { (<-m.work)() }}})
	if err != nil {
		return nil, err
	}
	m.id = objc.ID(class).Send(sel("new"))
	return m, nil
}

func (m *mainThread) do(f func()) {
	done := make(chan struct{})
	m.work <- func() { defer close(done); f() }
	m.id.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("run"), objc.ID(0), false)
	<-done
}

// The hardware's own state and any kind of input (CGEventSource.h).
const (
	hidState = 1
	anyInput = ^uint32(0)
)

type proof struct {
	*mainThread
	bridge, web, window objc.ID
	pictures            string
	event               func(source uintptr, code uint16, down bool) uintptr
	release             func(uintptr)
	flags               func(event uintptr, flags uint64)
	idle                func(state int32, kind uint32) float64
}

func (p *proof) toggle() {
	p.do(func() { p.bridge.Send(sel("toggle:"), objc.ID(0)) })
	time.Sleep(time.Second)
}

// js evaluates an expression in the page and returns its JSON.
func (p *proof) js(expr string) string {
	out := make(chan string, 1)
	block := objc.NewBlock(func(_ objc.Block, value, failure objc.ID) {
		if failure != 0 {
			out <- "error: " + goString(failure.Send(sel("description")))
			return
		}
		out <- goString(value)
	})
	defer block.Release()
	p.do(func() {
		p.web.Send(sel("evaluateJavaScript:completionHandler:"), str("JSON.stringify("+expr+")"), block)
	})
	select {
	case s := <-out:
		return s
	case <-time.After(5 * time.Second):
		return "error: no answer"
	}
}

// key puts a key's press and release in this application's own event queue,
// made from the keyboard's kind of event (a CGEvent), which an input method
// reads.
func (p *proof) key(code uint16, flags ...uint64) {
	for _, down := range []bool{true, false} {
		p.do(func() {
			e := p.event(0, code, down)
			for _, f := range flags {
				p.flags(e, f)
			}
			cls("NSApplication").Send(sel("sharedApplication")).Send(sel("postEvent:atStart:"), cls("NSEvent").Send(sel("eventWithCGEvent:"), e), false)
			p.release(e)
		})
		time.Sleep(60 * time.Millisecond)
	}
}

func (p *proof) loadEvents() error {
	lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW)
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&p.event, lib, "CGEventCreateKeyboardEvent")
	purego.RegisterLibFunc(&p.release, lib, "CFRelease")
	purego.RegisterLibFunc(&p.flags, lib, "CGEventSetFlags")
	purego.RegisterLibFunc(&p.idle, lib, "CGEventSourceSecondsSinceLastEventType")
	return nil
}

var keyCodes = map[rune]uint16{'a': 0, 'h': 4, 'c': 8, 'b': 11, 'o': 31, 'i': 34, 'n': 45, ' ': 49}

func (p *proof) typed(s string) {
	for _, c := range s {
		p.key(keyCodes[c])
	}
	time.Sleep(300 * time.Millisecond)
}
func (p *proof) enter()  { p.key(36); time.Sleep(500 * time.Millisecond) }
func (p *proof) escape() { p.key(53); time.Sleep(time.Second) }

// source selects an enabled keyboard input source by its id and returns the
// one selected before.
func (p *proof) source(id string) (before string) {
	p.do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW)
		if err != nil {
			return
		}
		var current func() objc.ID
		var property func(objc.ID, objc.ID) objc.ID
		var list func(objc.ID, bool) objc.ID
		var choose func(objc.ID) int32
		purego.RegisterLibFunc(&current, lib, "TISCopyCurrentKeyboardInputSource")
		purego.RegisterLibFunc(&property, lib, "TISGetInputSourceProperty")
		purego.RegisterLibFunc(&list, lib, "TISCreateInputSourceList")
		purego.RegisterLibFunc(&choose, lib, "TISSelectInputSource")
		key := str("TISPropertyInputSourceID")
		before = goString(property(current(), key))
		if found := list(cls("NSDictionary").Send(sel("dictionaryWithObject:forKey:"), str(id), key), false); found != 0 && objc.Send[uint64](found, sel("count")) > 0 {
			choose(found.Send(sel("objectAtIndex:"), uint64(0)))
		}
	})
	time.Sleep(time.Second)
	return before
}

func (p *proof) shown() (shown bool) {
	p.do(func() { shown = objc.Send[bool](p.window, sel("isVisible")) })
	return shown
}

func (p *proof) picture(name string) {
	if p.pictures == "" {
		return
	}
	done := make(chan struct{}, 1)
	block := objc.NewBlock(func(_ objc.Block, image, _ objc.ID) {
		if image != 0 {
			rep := cls("NSBitmapImageRep").Send(sel("imageRepWithData:"), image.Send(sel("TIFFRepresentation")))
			rep.Send(sel("representationUsingType:properties:"), uint64(4), cls("NSDictionary").Send(sel("dictionary"))).
				Send(sel("writeToFile:atomically:"), str(filepath.Join(p.pictures, name+".png")), true)
		}
		done <- struct{}{}
	})
	defer block.Release()
	p.do(func() { p.web.Send(sel("takeSnapshotWithConfiguration:completionHandler:"), objc.ID(0), block) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func subview(v objc.ID, class string) objc.ID {
	if objc.Send[bool](v, sel("isKindOfClass:"), objc.GetClass(class)) {
		return v
	}
	list := v.Send(sel("subviews"))
	for i := range objc.Send[uint64](list, sel("count")) {
		if found := subview(list.Send(sel("objectAtIndex:"), i), class); found != 0 {
			return found
		}
	}
	return 0
}

// find looks through the application's windows for a view of the class.
func (p *proof) find(class string) (view, window objc.ID) {
	p.do(func() {
		list := cls("NSApplication").Send(sel("sharedApplication")).Send(sel("windows"))
		for i := range objc.Send[uint64](list, sel("count")) {
			w := list.Send(sel("objectAtIndex:"), i)
			if v := w.Send(sel("contentView")); v != 0 && view == 0 {
				if view = subview(v, class); view != 0 {
					window = w
				}
			}
		}
	})
	return view, window
}

func prove() error {
	dir, err := os.MkdirTemp("/tmp", "cj-proof-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, "owner"), 0o700); err != nil {
		return err
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "owner", "owner.sock"))
	if err != nil {
		return err
	}
	d := &proofDaemon{questions: map[string]service.Question{}, status: service.Status{Complete: true}}
	d.ask("one", "What went wrong in the demo on Friday?", acp.Control{Kind: acp.ControlText})
	server := &http.Server{Handler: d}
	go server.Serve(listener)
	defer server.Close()
	client := local.NewClient(dir, service.Owner)
	defer client.Close()
	plugins, err := harness.NewRegistry(claude.Plugin{})
	if err != nil {
		return err
	}
	if err := loadFrameworks(); err != nil {
		return err
	}
	thread, err := newMainThread()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		defer cancel()
		result <- d.steps(&proof{mainThread: thread, pictures: os.Getenv("CUEJACK_PROOF_DIR")})
	}()
	if err := Run(ctx, &menubar.Controller{Client: client, Plugins: plugins}); err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		return fmt.Errorf("the proof did not end in its time")
	}
}

func (d *proofDaemon) steps(p *proof) error {
	time.Sleep(3 * time.Second)
	button, _ := p.find("NSStatusBarButton")
	if button == 0 {
		return fmt.Errorf("no status item")
	}
	p.do(func() { p.bridge = button.Send(sel("target")) })
	if err := p.loadEvents(); err != nil {
		return err
	}
	before := p.source(cmp.Or(os.Getenv("CUEJACK_PROOF_KEYS"), "com.apple.keylayout.ABC"))
	leave := sync.OnceFunc(func() {
		p.source(before)
		if p.window != 0 && p.shown() {
			p.toggle()
		}
	})
	defer leave()
	// The proof's keys are in this application's own queue, so input of the
	// hardware is a person who came back: the Mac is theirs at once.
	began := time.Now()
	go func() {
		for ; ; time.Sleep(200 * time.Millisecond) {
			if idle := p.idle(hidState, anyInput); idle < time.Since(began).Seconds()-1 {
				leave()
				fmt.Printf("STOPPED: a person uses the Mac (input %.1f s ago)\n", idle)
				os.Exit(3)
			}
		}
	}()
	p.toggle()
	if p.web, p.window = p.find("WKWebView"); p.web == 0 {
		return fmt.Errorf("no popover")
	}
	var failed []string
	check := func(what string, ok bool, got ...any) {
		fmt.Printf("%-5t %s %v\n", ok, what, got)
		if !ok {
			failed = append(failed, what)
		}
	}
	value := func() string { return p.js("document.activeElement.value??null") }
	focus := p.js("[document.hasFocus(),document.activeElement.tagName]")
	check("opening puts the focus in the first empty field", focus == `[true,"TEXTAREA"]`, focus)
	p.typed("abc")
	check("typing reaches it", value() == `"abc"`, value())
	p.escape()
	check("Escape closes the popover", !p.shown())
	if !p.shown() {
		p.toggle()
	}
	check("and keeps the text", value() == `"abc"`, value())
	height := func() string { return p.js("document.querySelector('.qf textarea').offsetHeight") }
	low := height()
	p.js("(()=>{let x=document.activeElement;x.value+='\\n'+'one long line of text that wraps in the box. '.repeat(3);x.dispatchEvent(new Event('input',{bubbles:true}));return 1})()")
	mid := height()
	p.js("(()=>{let x=document.activeElement;x.value+='\\nline'.repeat(20);x.dispatchEvent(new Event('input',{bubbles:true}));return 1})()")
	check("the text box grows to its bound", low == "28" && mid == "82" && height() == "136", low, mid, height())
	p.picture("grown")
	p.js("(()=>{let x=document.activeElement;x.value='';x.dispatchEvent(new Event('input',{bubbles:true}));return 1})()")

	// Real Chinese input while a poll brings a second question.
	pinyin := cmp.Or(os.Getenv("CUEJACK_PROOF_INPUT"), "com.apple.inputmethod.SCIM.ITABC")
	old := p.source(pinyin)
	defer p.source(old)
	now := p.source(pinyin)
	check("the Pinyin input source", now == pinyin, now)
	p.js("(window.box=document.activeElement,window.keys=[],box.addEventListener('keydown',e=>keys.push([e.key,e.keyCode,e.isComposing])),1)")
	p.typed("nihao")
	during := p.js("[composing,box.value]")
	check("a composition runs", strings.HasPrefix(during, "[true,"), during)
	d.ask("two", "Which port do I use?", acp.Control{Kind: acp.ControlNumber, Label: "Port"})
	time.Sleep(7 * time.Second)
	held := p.js("[composing,renderHeld,box.isConnected,box.value,document.querySelectorAll('.question').length]")
	check("a refresh does not break it", strings.HasPrefix(held, "[true,true,true,") && held[strings.LastIndex(held, ","):] == ",1]", held)
	p.picture("composition")
	p.typed(" ")
	time.Sleep(500 * time.Millisecond)
	after := p.js("[composing,document.activeElement.value,document.querySelectorAll('.question').length]")
	check("it ends in Chinese, and then the refresh comes", after == `[false,"你好",2]`, after)
	p.js("(window.keys=[],['keydown','compositionstart','compositionend','input'].forEach(k=>document.addEventListener(k,e=>keys.push([k,e.key||e.data,e.keyCode||0,document.activeElement.value]),true)),1)")
	p.typed("ni")
	time.Sleep(time.Second)
	p.escape()
	time.Sleep(time.Second)
	check("Escape in a composition ends only the composition", p.shown() && p.js("composing") == "false", p.js("[composing,document.activeElement.value]"))
	p.typed("hao")
	// The input method can take the keys late: Return comes only after them.
	composed := ""
	for range 25 {
		if composed = p.js("[composing,document.activeElement.value]"); composed == `[true,"你好hao"]` {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	check("a second composition runs", composed == `[true,"你好hao"]`, composed)
	p.enter()
	time.Sleep(time.Second)
	check("the Return of a composition does not send", d.sent() == 0 && value() == `"你好hao"` && p.js("document.querySelectorAll('.sending,.sent').length") == "0", p.js("[document.activeElement.value,keys]"))
	p.source(old)
	text := value()
	p.enter()
	time.Sleep(300 * time.Millisecond)
	d.Lock()
	n := len(d.answers)
	got := ""
	if n > 0 {
		b, _ := json.Marshal(d.answers[0].Inputs)
		got = string(b)
	}
	d.Unlock()
	check("Return sends the text", n == 1 && got == `[{"at":0,"text":`+text+`}]`, got+" "+text+" "+p.js("keys"))
	p.picture("sent")
	time.Sleep(2 * time.Second)

	// A form higher than the popover.
	fields := []acp.Control{}
	for i := range 14 {
		fields = append(fields, acp.Control{Kind: acp.ControlText, Label: fmt.Sprintf("Field %d", i+1)})
	}
	d.end()
	d.ask("tall", "I need these details.", fields...)
	time.Sleep(8 * time.Second)
	tall := "(()=>{let c=questionNode('tall'),m=document.getElementById('main').getBoundingClientRect(),b=c.querySelector('[data-q=\"tall/send\"]').getBoundingClientRect();return [c.offsetHeight>m.height,b.top>m.top&&b.bottom<=m.bottom,'f'+document.activeElement.at]})()"
	// Whole is: the field in use, its ring (4 px) and its refusal stand between the view's top and the soft edge
	// (12 px) of the buttons; in a list the choice also stands inside the list's box.
	whole := "(()=>{let x=document.activeElement,m=document.getElementById('main').getBoundingClientRect(),a=x.closest('.card').querySelector('.actions').getBoundingClientRect(),e=x.closest('.qfield').querySelector('.qerr')?.getBoundingClientRect(),l=x.closest('.many')?.getBoundingClientRect(),r=(x.closest('.qopt')||x).getBoundingClientRect(),low=Math.max(r.bottom+4,e?.bottom||0,l?.bottom||0);return [r.top-4>=m.top&&low<=a.top-11.5&&(!l||r.top>=l.top&&r.bottom<=l.bottom),'f'+x.at,!!e,Math.round(a.top-low)]})()"
	clear := func(what, field string) {
		time.Sleep(200 * time.Millisecond)
		got := p.js(whole)
		check(what, strings.HasPrefix(got, `[true,"`+field+`",`), got)
	}
	through := func(what string, n int, press func()) {
		var bad []string
		for range n {
			press()
			time.Sleep(60 * time.Millisecond)
			if got := p.js(whole); !strings.HasPrefix(got, "[true,") {
				bad = append(bad, got)
			}
		}
		check(what, len(bad) == 0, bad)
	}
	const tab, down, up, shift = 48, 125, 126, 0x20000
	p.js("(focusQuestion('tall'),1)")
	first := p.js(tall)
	check("a high form keeps Send in view", first == `[true,true,"f0"]`, first)
	through("Tab keeps each field whole", 13, func() { p.key(tab) })
	clear("the last field is whole", "f13")
	p.picture("tall")
	through("a growing box stays whole", 5, func() { p.typed("a"); p.key(36, shift) })
	clear("at its end too", "f13")
	p.picture("tall-grown")
	through("Shift-Tab keeps each field whole", 13, func() { p.key(tab, shift) })
	clear("up to the first", "f0")
	for _, at := range []int{7, 13} {
		f := fmt.Sprintf("f%d", at)
		d.Lock()
		d.refuse = at + 1
		d.Unlock()
		p.enter()
		time.Sleep(time.Second)
		clear("a refused field and its line are whole", f)
		check("and the line is there", strings.HasPrefix(p.js(whole), `[true,"`+f+`",true,`))
	}
	p.picture("tall-refused")
	d.Lock()
	d.refuse = -1
	d.Unlock()
	p.enter()
	time.Sleep(time.Second)
	general := p.js("(()=>{let c=questionNode('tall'),m=document.getElementById('main').getBoundingClientRect(),e=c.querySelector(':scope>.qerr').getBoundingClientRect();return [e.top>=m.top&&e.bottom<=c.querySelector('.actions').getBoundingClientRect().top-11.5,document.activeElement.dataset.q==='tall/send']})()")
	check("a refusal of the whole answer is in view, with the focus on Send", general == "[true,true]", general)

	// A list of choices in its own scroll box, low in a high form.
	fields = fields[:9]
	list := acp.Control{Kind: acp.ControlOne, Label: "Region"}
	for i := range 12 {
		list.Choices = append(list.Choices, acp.ControlChoice{Label: fmt.Sprintf("region-%d", i+1)})
	}
	d.end()
	d.ask("choices", "Where does it go?", append(fields, list)...)
	time.Sleep(8 * time.Second)
	p.js("([...document.querySelectorAll('[data-q]')].find(x=>x.at===9).focus(),1)")
	clear("a list is whole", "f9")
	through("the arrows keep the choice whole, down", 11, func() { p.key(down) })
	ring := p.js("(s=>s.outlineStyle+s.outlineOffset)(getComputedStyle(document.activeElement))")
	check("with its ring", ring == `"solid2px"`, ring)
	p.picture("tall-list")
	through("and up", 11, func() { p.key(up) })

	// The last click decides which question is open and has the focus, though
	// an earlier click still waits for its form.
	d.end()
	d.ask("left", "What is on the left?", acp.Control{Kind: acp.ControlText})
	d.ask("right", "What is on the right?", acp.Control{Kind: acp.ControlText})
	d.ask("row", "What does the caller ask?", acp.Control{Kind: acp.ControlText})
	d.Lock()
	d.status.Questions[2].Escalated = false // its caller's: only its row opens it
	d.Unlock()
	time.Sleep(8 * time.Second)
	const (
		openLeft  = "[...questionNode('left').querySelectorAll('button')].find(b=>b.textContent==='Answer').click()"
		openRight = "[...questionNode('right').querySelectorAll('button')].find(b=>b.textContent==='Answer').click()"
		openRow   = "openQuestion('row')"
		inUse     = "[document.hasFocus(),document.activeElement.dataset.q??null,document.querySelectorAll('.qf').length]"
	)
	click := func(what, want string, clicks ...string) {
		p.js("(" + strings.Join(clicks, ",") + ",1)")
		time.Sleep(2 * time.Second)
		got := p.js(inUse)
		check(what, got == `[true,"`+want+`/0",1]`, got)
	}
	click("a folded card's Answer opens it with the focus", "right", openRight)
	p.typed("abc")
	check("and typing reaches it", value() == `"abc"`, value())
	click("a card's click after a row's wins", "left", openRow, openLeft)
	click("a row's click after a card's wins", "row", openRight, openRow)
	p.picture("last-click")
	d.ask("late", "And what came late?", acp.Control{Kind: acp.ControlText})
	time.Sleep(8 * time.Second)
	kept20 := p.js(inUse)
	check("a new question does not take the focus", kept20 == `[true,"row/0",1]`, kept20)

	// The question sheet: "Open to agents outside this Mac".
	d.end()
	time.Sleep(6 * time.Second)
	const sheet = "[document.hasFocus(),document.activeElement.dataset.sheet??null,document.querySelectorAll('#ask').length]"
	patches := func() int { d.Lock(); defer d.Unlock(); return d.patches }
	asks := func(what string) {
		p.js("(send('open-to-agents',{value:true,revision:1}),1)")
		time.Sleep(2 * time.Second) // until its buttons work
		got := p.js(sheet)
		check(what, got == `[true,"yes",1]`, got)
	}
	asks("a question takes the focus")
	p.picture("sheet")
	p.escape()
	check("Escape cancels it and leaves the popover open", p.shown() && p.js("document.querySelectorAll('#ask').length") == "0" && patches() == 0, p.js(sheet), patches())
	asks("it asks again")
	p.key(tab)
	check("Tab stays in it", p.js(sheet) == `[true,"no",1]`, p.js(sheet))
	p.enter()
	check("Return on Cancel cancels", p.js("document.querySelectorAll('#ask').length") == "0" && patches() == 0, patches())
	asks("and again")
	p.toggle()
	time.Sleep(time.Second)
	p.toggle()
	check("a close cancels it", p.shown() && p.js("document.querySelectorAll('#ask').length") == "0" && patches() == 0, patches())
	asks("and a last time")
	p.enter()
	time.Sleep(time.Second)
	check("Return on the act does it once", p.js("document.querySelectorAll('#ask').length") == "0" && patches() == 1, patches())

	// A secret goes with the popover, the rest stays.
	d.end()
	d.ask("secret", "What opens the registry?", acp.Control{Kind: acp.ControlSecret, Label: "Password"}, acp.Control{Kind: acp.ControlText, Label: "User"})
	time.Sleep(8 * time.Second)
	kept := "JSON.stringify([[...answers.values()].map(d=>[...d.inputs]),[...document.querySelectorAll('.qf input,.qf textarea')].map(x=>x.value)])"
	p.js("(focusQuestion('secret'),1)")
	p.typed("chanaan")
	p.key(tab)
	p.typed("bob")
	typed := p.js(kept)
	p.escape()
	shut := p.js(kept)
	if !p.shown() {
		p.toggle()
	}
	check("a secret goes when the popover closes", strings.Contains(typed, "chanaan") && !strings.Contains(shut, "chanaan"))
	check("and the rest stays", strings.Contains(p.js(kept), "bob") && p.js("document.activeElement.at") == "0", p.js(kept))
	p.toggle()
	if len(failed) > 0 {
		return fmt.Errorf("%d of the steps failed: %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}

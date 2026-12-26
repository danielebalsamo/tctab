package main

// extra.go: punteggio per set, gironi all'italiana, doppi, classifica di circolo
// (con la classifica interna dei 4.NC), backup/ripristino e dati per la pagina pubblica.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------- categorie ----------

var catKeys = []string{"M", "F", "DM", "DF", "DX"}

func validCat(k string) bool {
	for _, c := range catKeys {
		if c == k {
			return true
		}
	}
	return false
}

func isDoubles(k string) bool { return strings.HasPrefix(k, "D") }

func catTitle(k string) string {
	switch k {
	case "M":
		return "Singolare maschile"
	case "F":
		return "Singolare femminile"
	case "DM":
		return "Doppio maschile"
	case "DF":
		return "Doppio femminile"
	case "DX":
		return "Doppio misto"
	}
	return k
}

func pdfName(which string) string {
	switch which {
	case "M":
		return "Tabellone_Maschile"
	case "F":
		return "Tabellone_Femminile"
	case "DM":
		return "Doppio_Maschile"
	case "DF":
		return "Doppio_Femminile"
	case "DX":
		return "Doppio_Misto"
	}
	return "Tabelloni"
}

func todayISO() string { return time.Now().Format("2006-01-02") }

func normFmt(s string) string {
	if s == "stb" {
		return "stb"
	}
	return "bo3"
}

func findAny(id int) *Player {
	if p := findPlayer(id); p != nil {
		return p
	}
	for i := range st.Coppie {
		if st.Coppie[i].ID == id {
			return &st.Coppie[i]
		}
	}
	return nil
}

func playersForKey(key string) ([]Player, error) {
	if !validCat(key) {
		return nil, errors.New("categoria non valida")
	}
	var pl []Player
	if isDoubles(key) {
		for _, c := range st.Coppie {
			if c.Cat == key {
				pl = append(pl, c)
			}
		}
		if len(pl) < 2 {
			return nil, errors.New("servono almeno 2 coppie")
		}
		return pl, nil
	}
	for _, p := range st.Players {
		if p.Iscritto && p.Sesso == key {
			pl = append(pl, p)
		}
	}
	if len(pl) < 2 {
		return nil, errors.New("servono almeno 2 iscritti per fare il tabellone")
	}
	return pl, nil
}

// ---------- set e punteggi ----------

type SetRes struct {
	A int `json:"a"`
	B int `json:"b"`
}

func (m *Match) reset() {
	m.W, m.Score, m.Sets, m.Ex, m.Data = 0, "", nil, "", ""
}

var reSetTok = regexp.MustCompile(`^(\d+)\s*[-/:]\s*(\d+)`)

func parseScore(s string) []SetRes {
	var out []SetRes
	clean := strings.NewReplacer("[", " ", "]", " ").Replace(s)
	for _, f := range strings.Fields(clean) {
		m := reSetTok.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		out = append(out, SetRes{A: a, B: b})
	}
	return out
}

func matchSets(m *Match) []SetRes {
	if len(m.Sets) > 0 {
		return m.Sets
	}
	return parseScore(m.Score)
}

func decideSets(sets []SetRes, format, ex string, perde int) (int, error) {
	if len(sets) > 3 {
		return 0, errors.New("al massimo 3 set")
	}
	if ex == "wo" {
		return 3 - perde, nil
	}
	wa, wb := 0, 0
	for i, s := range sets {
		if s.A < 0 || s.B < 0 {
			return 0, errors.New("punteggio non valido")
		}
		if wa == 2 || wb == 2 {
			return 0, errors.New("il match era gia' finito: c'e' un set in piu'")
		}
		last := i == len(sets)-1
		if !(ex == "rit" && last) {
			hi, lo := s.A, s.B
			if lo > hi {
				hi, lo = lo, hi
			}
			if format == "stb" && i == 2 {
				if hi < 10 || hi-lo < 2 {
					return 0, errors.New("il tie-break a 10 si vince con almeno 10 punti e 2 di scarto (es. 10-7)")
				}
			} else if !((hi >= 6 && hi-lo >= 2) || (hi == 7 && lo == 6)) {
				return 0, fmt.Errorf("set %d non valido (es. 6-4, 7-5, 7-6)", i+1)
			}
		}
		if s.A > s.B {
			wa++
		} else if s.B > s.A {
			wb++
		} else if !(ex == "rit" && last) {
			return 0, fmt.Errorf("set %d in parita'", i+1)
		}
	}
	if ex == "rit" {
		return 3 - perde, nil
	}
	if wa == 2 {
		return 1, nil
	}
	if wb == 2 {
		return 2, nil
	}
	return 0, errors.New("punteggio incompleto: serve chi vince 2 set")
}

func scoreString(sets []SetRes, format, ex string) string {
	if ex == "wo" {
		return "W.O."
	}
	var parts []string
	for i, s := range sets {
		if format == "stb" && i == 2 {
			parts = append(parts, fmt.Sprintf("[%d-%d]", s.A, s.B))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", s.A, s.B))
		}
	}
	out := strings.Join(parts, " ")
	if ex == "rit" {
		out = strings.TrimSpace(out + " rit.")
	}
	return out
}

func applyResult(m *Match, format string, sets []SetRes, ex, perde string) error {
	if m.A <= 0 || m.B <= 0 {
		return errors.New("la partita non e' ancora definita")
	}
	if ex != "" && ex != "wo" && ex != "rit" {
		return errors.New("esito non valido")
	}
	side := 0
	if perde == "A" {
		side = 1
	} else if perde == "B" {
		side = 2
	}
	if ex != "" && side == 0 {
		return errors.New("indica chi si ritira o non si presenta")
	}
	w, err := decideSets(sets, format, ex, side)
	if err != nil {
		return err
	}
	if ex == "wo" {
		sets = nil
	}
	m.Sets, m.Ex = sets, ex
	if w == 1 {
		m.W = m.A
	} else {
		m.W = m.B
	}
	m.Score = scoreString(sets, format, ex)
	m.Data = todayISO()
	return nil
}

func gamesOf(sets []SetRes, format string) (int, int) {
	ga, gb := 0, 0
	for i, s := range sets {
		if format == "stb" && i == 2 {
			if s.A > s.B {
				ga++
			} else if s.B > s.A {
				gb++
			}
			continue
		}
		ga += s.A
		gb += s.B
	}
	return ga, gb
}

func setsWon(sets []SetRes) (int, int) {
	a, b := 0, 0
	for _, s := range sets {
		if s.A > s.B {
			a++
		} else if s.B > s.A {
			b++
		}
	}
	return a, b
}

// ---------- gironi all'italiana ----------

type RRPoints struct {
	Win20  int `json:"win20"`
	Win21  int `json:"win21"`
	Loss12 int `json:"loss12"`
	Loss02 int `json:"loss02"`
}

func defaultRRPoints() RRPoints {
	return RRPoints{Win20: 3, Win21: 2, Loss12: 1, Loss02: 0}
}

type RRMatch struct {
	Match
	G int `json:"g"`
	R int `json:"r"`
}

type RR struct {
	Fmt     string    `json:"fmt"`
	Groups  [][]int   `json:"groups"`
	Matches []RRMatch `json:"matches"`
	Created string    `json:"created"`
	Points  *RRPoints `json:"points,omitempty"`
}

func (rr *RR) points() RRPoints {
	if rr == nil || rr.Points == nil {
		return defaultRRPoints()
	}
	p := *rr.Points
	if p.Win20 == 0 && p.Win21 == 0 && p.Loss12 == 0 && p.Loss02 == 0 {
		return defaultRRPoints()
	}
	return p
}

type Stand struct {
	ID  int `json:"id"`
	G   int `json:"g"`
	V   int `json:"v"`
	P   int `json:"p"`
	SV  int `json:"sv"`
	SP  int `json:"sp"`
	GV  int `json:"gv"`
	GP  int `json:"gp"`
	Pt  int `json:"pt"`
	Pos int `json:"pos"`
}

func roundRobinPairs(ids []int) [][3]int {
	arr := append([]int(nil), ids...)
	if len(arr)%2 == 1 {
		arr = append(arr, 0)
	}
	n := len(arr)
	var out [][3]int
	for r := 0; r < n-1; r++ {
		for i := 0; i < n/2; i++ {
			a, b := arr[i], arr[n-1-i]
			if a != 0 && b != 0 {
				out = append(out, [3]int{a, b, r + 1})
			}
		}
		last := arr[n-1]
		copy(arr[2:], arr[1:n-1])
		arr[1] = last
	}
	return out
}

func makeRR(players []Player, ngroups int, rng *rand.Rand) *RR {
	n := len(players)
	if ngroups < 1 {
		ngroups = 1
	}
	if ngroups > n/2 {
		ngroups = n / 2
	}
	if ngroups < 1 {
		ngroups = 1
	}
	ps := append([]Player(nil), players...)
	rng.Shuffle(len(ps), func(i, j int) { ps[i], ps[j] = ps[j], ps[i] })
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Forza != ps[j].Forza {
			return ps[i].Forza < ps[j].Forza
		}
		return internalPts[ps[i].ID] > internalPts[ps[j].ID]
	})
	groups := make([][]int, ngroups)
	for i, p := range ps {
		row, col := i/ngroups, i%ngroups
		if row%2 == 1 {
			col = ngroups - 1 - col
		}
		groups[col] = append(groups[col], p.ID)
	}
	pts := defaultRRPoints()
	rr := &RR{Groups: groups, Created: nowStamp(), Points: &pts}
	for gi, g := range groups {
		for _, pr := range roundRobinPairs(g) {
			rr.Matches = append(rr.Matches, RRMatch{Match: Match{A: pr[0], B: pr[1]}, G: gi, R: pr[2]})
		}
	}
	return rr
}

func rrStandings(rr *RR) [][]Stand {
	pts := rr.points()
	res := make([][]Stand, len(rr.Groups))
	for gi, g := range rr.Groups {
		m := map[int]*Stand{}
		for _, id := range g {
			m[id] = &Stand{ID: id}
		}
		h2h := map[[2]int]bool{}
		for i := range rr.Matches {
			x := &rr.Matches[i]
			if x.G != gi || x.W <= 0 {
				continue
			}
			a, b := m[x.A], m[x.B]
			if a == nil || b == nil {
				continue
			}
			win, los := a, b
			if x.W == x.B {
				win, los = b, a
			}
			h2h[[2]int{win.ID, los.ID}] = true
			a.G++
			b.G++
			win.V++
			los.P++
			if x.Ex == "wo" {
				win.Pt += pts.Win20
				los.Pt += pts.Loss02
				continue
			}
			sets := matchSets(&x.Match)
			sa, sb := setsWon(sets)
			winSets, losSets := sa, sb
			if x.W == x.B {
				winSets, losSets = sb, sa
			}
			if winSets >= 2 && losSets == 0 {
				win.Pt += pts.Win20
				los.Pt += pts.Loss02
			} else if winSets >= 2 && losSets == 1 {
				win.Pt += pts.Win21
				los.Pt += pts.Loss12
			} else {
				win.Pt += pts.Win21
				los.Pt += pts.Loss02
			}
			ga, gb := gamesOf(sets, rr.Fmt)
			a.SV, a.SP, a.GV, a.GP = a.SV+sa, a.SP+sb, a.GV+ga, a.GP+gb
			b.SV, b.SP, b.GV, b.GP = b.SV+sb, b.SP+sa, b.GV+gb, b.GP+ga
		}
		list := make([]Stand, 0, len(g))
		cnt := map[int]int{}
		for _, id := range g {
			list = append(list, *m[id])
			cnt[m[id].Pt]++
		}
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.Pt != b.Pt {
				return a.Pt > b.Pt
			}
			if cnt[a.Pt] == 2 {
				ab, ba := h2h[[2]int{a.ID, b.ID}], h2h[[2]int{b.ID, a.ID}]
				if ab != ba {
					return ab
				}
			}
			if da, db := a.SV-a.SP, b.SV-b.SP; da != db {
				return da > db
			}
			if da, db := a.GV-a.GP, b.GV-b.GP; da != db {
				return da > db
			}
			return a.ID < b.ID
		})
		for i := range list {
			list[i].Pos = i + 1
		}
		res[gi] = list
	}
	return res
}

// ---------- classifica di circolo ----------

type PuntiParams struct {
	Vittoria  float64 `json:"vittoria"`
	Sconfitta float64 `json:"sconfitta"`
	Mesi      int     `json:"mesi"`
}

func defaultParams() PuntiParams { return PuntiParams{Vittoria: 10, Sconfitta: 6, Mesi: 12} }

type LedgerRow struct {
	Key    string         `json:"key"`
	Torneo int            `json:"torneo"`
	Titolo string         `json:"titolo"`
	Data   string         `json:"data"`
	Cat    string         `json:"cat"`
	Turno  string         `json:"turno"`
	P1     []int          `json:"p1"`
	P2     []int          `json:"p2"`
	N1     string         `json:"n1"`
	N2     string         `json:"n2"`
	W      int            `json:"w"`
	Score  string         `json:"score"`
	Ex     string         `json:"ex,omitempty"`
	Pt1    float64        `json:"pt1"`
	Pt2    float64        `json:"pt2"`
	Nomi   map[int]string `json:"nomi,omitempty"`
}

type RankRow struct {
	Pos   int     `json:"pos"`
	ID    int     `json:"id"`
	Nome  string  `json:"nome"`
	Class string  `json:"class"`
	Pt12  float64 `json:"pt12"`
	PtTot float64 `json:"ptTot"`
	G     int     `json:"g"`
	V     int     `json:"v"`
	P     int     `json:"p"`
	SV    int     `json:"sv"`
	SP    int     `json:"sp"`
	NC    bool    `json:"nc"`
}

var (
	circoloPath string
	internalPts = map[int]float64{}
)

func round1(x float64) float64 { return math.Round(x*10) / 10 }

func matchPoints(sets []SetRes, format string, w int, ex string, pr PuntiParams) (float64, float64) {
	if ex == "wo" {
		return 0, 0
	}
	ga, gb := gamesOf(sets, format)
	shareA := 0.5
	if ga+gb > 0 {
		shareA = float64(ga) / float64(ga+gb)
	}
	shareB := 1 - shareA
	if w == 1 {
		return round1(pr.Vittoria * (0.5 + 0.5*shareA)), round1(pr.Sconfitta * shareB)
	}
	return round1(pr.Sconfitta * shareA), round1(pr.Vittoria * (0.5 + 0.5*shareB))
}

func memberIDs(p *Player) []int {
	if len(p.Membri) > 0 {
		return p.Membri
	}
	return []int{p.ID}
}

func labelOf(p *Player) string {
	full, short := p.display()
	if len(p.Membri) > 0 {
		return full
	}
	return short
}

func syncLedger() {
	old := map[string]LedgerRow{}
	var keep []LedgerRow
	for _, r := range st.Ledger {
		if r.Torneo == st.TorneoID {
			old[r.Key] = r
		} else {
			keep = append(keep, r)
		}
	}
	var cur []LedgerRow
	add := func(key, cat, turno, format string, m *Match) {
		if m.A <= 0 || m.B <= 0 || m.W <= 0 {
			return
		}
		pa, pb := findAny(m.A), findAny(m.B)
		if pa == nil || pb == nil {
			return
		}
		sets := matchSets(m)
		r := LedgerRow{Key: key, Torneo: st.TorneoID, Titolo: st.Title, Cat: cat, Turno: turno, Score: m.Score, Ex: m.Ex}
		r.P1, r.P2 = memberIDs(pa), memberIDs(pb)
		r.N1, r.N2 = labelOf(pa), labelOf(pb)
		r.Nomi = map[int]string{}
		for _, id := range append(append([]int(nil), r.P1...), r.P2...) {
			if p := findPlayer(id); p != nil {
				r.Nomi[id] = strings.TrimSpace(p.Cognome + " " + p.Nome)
			}
		}
		r.W = 2
		if m.W == m.A {
			r.W = 1
		}
		r.Data = m.Data
		if r.Data == "" {
			if o, ok := old[key]; ok && o.Score == m.Score && o.W == r.W && o.Data != "" {
				r.Data = o.Data
			} else {
				r.Data = todayISO()
			}
		}
		r.Pt1, r.Pt2 = matchPoints(sets, format, r.W, m.Ex, st.Params)
		cur = append(cur, r)
	}
	for _, k := range catKeys {
		if d := st.Draws[k]; d != nil {
			for r := range d.Rounds {
				for i := range d.Rounds[r] {
					add(fmt.Sprintf("%d|E|%s|%d|%d", st.TorneoID, k, r, i), k, roundName(d.Size>>uint(r)), d.Fmt, &d.Rounds[r][i])
				}
			}
		}
		if rr := st.RRs[k]; rr != nil {
			for i := range rr.Matches {
				x := &rr.Matches[i]
				add(fmt.Sprintf("%d|R|%s|%d", st.TorneoID, k, i), k, fmt.Sprintf("Girone %c, turno %d", 'A'+x.G, x.R), rr.Fmt, &x.Match)
			}
		}
	}
	st.Ledger = append(keep, cur...)
}

func isNCPlayer(p *Player) bool {
	return strings.TrimSpace(p.Classifica) == "" || rankValue(p.Classifica) >= 4.7 || p.Esito == "NON AGONISTA"
}

func computeRanks() {
	cut := time.Now().AddDate(0, -st.Params.Mesi, 0).Format("2006-01-02")
	agg := map[int]*RankRow{}
	get := func(id int, fallback string) *RankRow {
		if r, ok := agg[id]; ok {
			return r
		}
		r := &RankRow{ID: id, Nome: fallback}
		if p := findPlayer(id); p != nil {
			r.Nome = strings.TrimSpace(p.Cognome + " " + p.Nome)
			r.Class = p.Classifica
			r.NC = isNCPlayer(p)
		}
		agg[id] = r
		return r
	}
	for _, lr := range st.Ledger {
		if lr.Ex == "wo" {
			continue
		}
		sets := parseScore(lr.Score)
		sa, sb := setsWon(sets)
		for side := 1; side <= 2; side++ {
			ids, pts, sv, sp := lr.P1, lr.Pt1, sa, sb
			if side == 2 {
				ids, pts, sv, sp = lr.P2, lr.Pt2, sb, sa
			}
			for _, id := range ids {
				r := get(id, lr.Nomi[id])
				r.PtTot += pts
				if lr.Data >= cut {
					r.Pt12 += pts
				}
				r.G++
				if lr.W == side {
					r.V++
				} else {
					r.P++
				}
				r.SV += sv
				r.SP += sp
			}
		}
	}
	for _, p := range st.Players {
		if p.Iscritto && isNCPlayer(&p) {
			get(p.ID, "")
		}
	}
	var all []RankRow
	for _, r := range agg {
		r.Pt12, r.PtTot = round1(r.Pt12), round1(r.PtTot)
		all = append(all, *r)
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.Pt12 != b.Pt12 {
			return a.Pt12 > b.Pt12
		}
		if a.PtTot != b.PtTot {
			return a.PtTot > b.PtTot
		}
		if a.V != b.V {
			return a.V > b.V
		}
		return a.Nome < b.Nome
	})
	st.Circolo, st.Interna = nil, nil
	internalPts = map[int]float64{}
	for _, r := range all {
		if r.G > 0 {
			r.Pos = len(st.Circolo) + 1
			st.Circolo = append(st.Circolo, r)
		}
		if r.NC {
			r.Pos = len(st.Interna) + 1
			st.Interna = append(st.Interna, r)
			internalPts[r.ID] = r.Pt12
		}
	}
}

func refresh() {
	if st.Draws == nil {
		st.Draws = map[string]*Draw{}
	}
	if st.RRs == nil {
		st.RRs = map[string]*RR{}
	}
	if st.Params.Mesi <= 0 {
		st.Params.Mesi = 12
	}
	if st.Params.Vittoria <= 0 {
		st.Params.Vittoria = 10
	}
	if st.Params.Sconfitta < 0 {
		st.Params.Sconfitta = 0
	}
	st.RRStand = map[string][][]Stand{}
	for k, rr := range st.RRs {
		st.RRStand[k] = rrStandings(rr)
	}
	syncLedger()
	computeRanks()
	_, e1 := os.Stat(filepath.Join(dataDir, "tclogo.png"))
	_, e2 := os.Stat(filepath.Join(dataDir, "favicon.png"))
	st.LogoCustom, st.FaviconCustom = e1 == nil, e2 == nil
}

type CircoloFile struct {
	Params     PuntiParams `json:"params"`
	TorneoID   int         `json:"torneoId"`
	Aggiornato string      `json:"aggiornato"`
	Ledger     []LedgerRow `json:"ledger"`
	Circolo    []RankRow   `json:"classificaCircolo"`
	Interna    []RankRow   `json:"classificaInterna"`
}

func writeCircolo() {
	if circoloPath == "" {
		return
	}
	writeJSONFile(circoloPath, &CircoloFile{Params: st.Params, TorneoID: st.TorneoID, Aggiornato: nowStamp(),
		Ledger: st.Ledger, Circolo: st.Circolo, Interna: st.Interna})
}

func loadCircolo() {
	st.Params, st.TorneoID, st.Ledger = defaultParams(), 0, nil
	if circoloPath == "" {
		return
	}
	b, err := os.ReadFile(circoloPath)
	if err != nil {
		return
	}
	var f CircoloFile
	if json.Unmarshal(b, &f) != nil {
		return
	}
	if f.Params != (PuntiParams{}) {
		st.Params = f.Params
	}
	st.TorneoID, st.Ledger = f.TorneoID, f.Ledger
}

// ---------- backup e ripristino ----------

func backupZip() ([]byte, error) {
	save()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range []string{statePath, dbPath, circoloPath, filepath.Join(dataDir, "tenniscall.csv"), filepath.Join(dataDir, "tclogo.png"), filepath.Join(dataDir, "favicon.png")} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		w, err := zw.Create(filepath.Base(p))
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func restoreZip(data []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return errors.New("il file non e' un backup valido (serve il .zip scaricato con \"Scarica backup\")")
	}
	allowed := map[string]bool{
		filepath.Base(statePath): true, filepath.Base(dbPath): true,
		filepath.Base(circoloPath): true, "tenniscall.csv": true, "tclogo.png": true, "favicon.png": true,
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		name := filepath.Base(f.Name)
		if f.FileInfo().IsDir() || !allowed[name] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 20<<20))
		rc.Close()
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".json") && !json.Valid(b) {
			return fmt.Errorf("il file %s del backup e' danneggiato", name)
		}
		files[name] = b
	}
	if files[filepath.Base(statePath)] == nil && files[filepath.Base(dbPath)] == nil {
		return errors.New("nel file non ci sono i dati del torneo: non sembra un backup di questo programma")
	}
	if cur, err := backupZip(); err == nil {
		os.WriteFile(filepath.Join(dataDir, "prima_del_ripristino_"+time.Now().Format("20060102_150405")+".zip"), cur, 0644)
	}
	for name, b := range files {
		path := filepath.Join(dataDir, name)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, b, 0644); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	loadState()
	st.ServerMode = serverMode
	return nil
}

// ---------- pagina pubblica ----------

func isPublicPath(p string) bool {
	return p == "/pubblico" || p == "/pubblico/" || p == "/api/pub" || p == "/logo.png" || p == "/favicon.png" || p == "/favicon.ico" || p == "/apple-touch-icon.png" || p == "/apple-touch-icon-precomposed.png"
}

type pubCat struct {
	Key   string      `json:"key"`
	Nome  string      `json:"nome"`
	Draw  *Draw       `json:"draw,omitempty"`
	RR    *RR         `json:"rr,omitempty"`
	Stand [][]Stand   `json:"stand,omitempty"`
}

type pubData struct {
	Title      string         `json:"title"`
	Date       string         `json:"date"`
	Luogo      string         `json:"luogo"`
	Aggiornato string         `json:"aggiornato"`
	Mesi       int            `json:"mesi"`
	Nomi       map[int]string `json:"nomi"`
	Rank       map[int]string `json:"rank"`
	Cats       []pubCat       `json:"cats"`
	Circolo    []RankRow      `json:"circolo"`
	Interna    []RankRow      `json:"interna"`
}

func buildPub() pubData {
	pd := pubData{Title: st.Title, Date: st.Date, Luogo: st.Luogo, Aggiornato: nowStamp(), Mesi: st.Params.Mesi,
		Nomi: map[int]string{}, Rank: map[int]string{}, Circolo: st.Circolo, Interna: st.Interna}
	use := func(id int) {
		if id <= 0 {
			return
		}
		if p := findAny(id); p != nil {
			pd.Nomi[id] = strings.TrimSpace(p.Cognome + " " + p.Nome)
			pd.Rank[id] = strings.TrimSpace(p.Classifica)
		}
	}
	for _, k := range catKeys {
		c := pubCat{Key: k, Nome: catTitle(k)}
		if d := st.Draws[k]; d != nil {
			c.Draw = d
			for _, m := range d.Rounds[0] {
				use(m.A)
				use(m.B)
			}
		} else if rr := st.RRs[k]; rr != nil {
			c.RR = rr
			c.Stand = st.RRStand[k]
			for _, g := range rr.Groups {
				for _, id := range g {
					use(id)
				}
			}
		} else {
			continue
		}
		pd.Cats = append(pd.Cats, c)
	}
	return pd
}

// ---------- API ----------

func registerExtra(mux *http.ServeMux) {
	mux.HandleFunc("/api/setscore", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Kind  string   `json:"kind"`
			Key   string   `json:"key"`
			Round int      `json:"round"`
			Match int      `json:"match"`
			Sets  []SetRes `json:"sets"`
			Ex    string   `json:"ex"`
			Perde string   `json:"perde"`
			Clear bool     `json:"clear"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if b.Kind == "R" {
			rr := st.RRs[b.Key]
			if rr == nil || b.Match < 0 || b.Match >= len(rr.Matches) {
				return nil, errors.New("partita non trovata")
			}
			m := &rr.Matches[b.Match].Match
			if b.Clear {
				m.reset()
				return &st, nil
			}
			if err := applyResult(m, rr.Fmt, b.Sets, b.Ex, b.Perde); err != nil {
				return nil, err
			}
			return &st, nil
		}
		d := st.Draws[b.Key]
		if d == nil || b.Round < 0 || b.Round >= len(d.Rounds) || b.Match < 0 || b.Match >= len(d.Rounds[b.Round]) {
			return nil, errors.New("partita non trovata")
		}
		m := &d.Rounds[b.Round][b.Match]
		if b.Clear {
			m.reset()
		} else if err := applyResult(m, d.Fmt, b.Sets, b.Ex, b.Perde); err != nil {
			return nil, err
		}
		recompute(d)
		return &st, nil
	}))

	mux.HandleFunc("/api/rr", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Key    string `json:"key"`
			Groups int    `json:"groups"`
			Fmt    string `json:"fmt"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		pl, err := playersForKey(b.Key)
		if err != nil {
			return nil, err
		}
		rr := makeRR(pl, b.Groups, rand.New(rand.NewSource(time.Now().UnixNano())))
		rr.Fmt = normFmt(b.Fmt)
		st.RRs[b.Key] = rr
		delete(st.Draws, b.Key)
		return &st, nil
	}))
	mux.HandleFunc("/api/rr/points", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Key    string   `json:"key"`
			Points RRPoints `json:"points"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if !validCat(b.Key) {
			return nil, errors.New("categoria non valida")
		}
		rr := st.RRs[b.Key]
		if rr == nil {
			return nil, errors.New("girone non trovato")
		}
		if b.Points.Win20 < 0 || b.Points.Win21 < 0 || b.Points.Loss12 < 0 || b.Points.Loss02 < 0 {
			return nil, errors.New("i punti non possono essere negativi")
		}
		cp := b.Points
		rr.Points = &cp
		return &st, nil
	}))
	mux.HandleFunc("/api/rr/edit", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Key     string  `json:"key"`
			Groups  [][]int `json:"groups"`
			Confirm bool    `json:"confirm"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if !validCat(b.Key) {
			return nil, errors.New("categoria non valida")
		}
		rr := st.RRs[b.Key]
		if rr == nil {
			return nil, errors.New("girone non trovato")
		}
		if len(b.Groups) == 0 {
			return nil, errors.New("inserisci almeno un girone")
		}
		seen := map[int]bool{}
		var cleanGroups [][]int
		for _, g := range b.Groups {
			var cg []int
			for _, id := range g {
				if id <= 0 {
					continue
				}
				if findAny(id) == nil {
					return nil, fmt.Errorf("partecipante %d non trovato", id)
				}
				if seen[id] {
					return nil, fmt.Errorf("partecipante %d presente in piu' gironi", id)
				}
				seen[id] = true
				cg = append(cg, id)
			}
			if len(cg) > 0 {
				cleanGroups = append(cleanGroups, cg)
			}
		}
		if len(cleanGroups) == 0 {
			return nil, errors.New("i gironi non possono essere vuoti")
		}
		played := 0
		for _, m := range rr.Matches {
			if m.W > 0 || strings.TrimSpace(m.Score) != "" {
				played++
			}
		}
		if played > 0 && !b.Confirm {
			return nil, fmt.Errorf("la modifica azzera %d risultati gia' inseriti: conferma l'operazione", played)
		}
		var matches []RRMatch
		for gi, grp := range cleanGroups {
			for _, pr := range roundRobinPairs(grp) {
				matches = append(matches, RRMatch{
					Match: Match{A: pr[0], B: pr[1]},
					G:     gi,
					R:     pr[2],
				})
			}
		}
		rr.Groups = cleanGroups
		rr.Matches = matches
		return &st, nil
	}))
	mux.HandleFunc("/api/rr/delete", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Key string `json:"key"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		delete(st.RRs, b.Key)
		return &st, nil
	}))

	mux.HandleFunc("/api/coppia/add", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			Cat string `json:"cat"`
			A   int    `json:"a"`
			B   int    `json:"b"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if !isDoubles(b.Cat) || !validCat(b.Cat) {
			return nil, errors.New("categoria di doppio non valida")
		}
		pa, pb := findPlayer(b.A), findPlayer(b.B)
		if pa == nil || pb == nil || b.A == b.B {
			return nil, errors.New("scegli due giocatori diversi")
		}
		switch b.Cat {
		case "DM":
			if pa.Sesso != "M" || pb.Sesso != "M" {
				return nil, errors.New("nel doppio maschile servono due uomini")
			}
		case "DF":
			if pa.Sesso != "F" || pb.Sesso != "F" {
				return nil, errors.New("nel doppio femminile servono due donne")
			}
		case "DX":
			if pa.Sesso == pb.Sesso {
				return nil, errors.New("nel doppio misto servono un uomo e una donna")
			}
		}
		if st.Draws[b.Cat] != nil || st.RRs[b.Cat] != nil {
			return nil, errors.New("c'e' gia' un tabellone per questo doppio: eliminalo prima di cambiare le coppie")
		}
		for _, c := range st.Coppie {
			if c.Cat != b.Cat {
				continue
			}
			for _, mm := range c.Membri {
				if mm == b.A || mm == b.B {
					return nil, errors.New("uno dei due giocatori e' gia' in una coppia di questa categoria")
				}
			}
		}
		st.Coppie = append(st.Coppie, Player{
			ID: st.NextID, Cognome: strings.TrimSpace(pa.Cognome) + " / " + strings.TrimSpace(pb.Cognome),
			Classifica: strings.TrimSpace(pa.Classifica) + " / " + strings.TrimSpace(pb.Classifica),
			Forza:      (pa.Forza + pb.Forza) / 2, Esito: "COPPIA", Iscritto: true, Cat: b.Cat, Membri: []int{b.A, b.B},
		})
		st.NextID++
		return &st, nil
	}))
	mux.HandleFunc("/api/coppia/delete", api(func(r *http.Request) (interface{}, error) {
		var b struct {
			ID int `json:"id"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		for _, d := range st.Draws {
			for _, m := range d.Rounds[0] {
				if m.A == b.ID || m.B == b.ID {
					return nil, errors.New("la coppia e' nel tabellone: elimina prima il tabellone")
				}
			}
		}
		for _, rr := range st.RRs {
			for _, g := range rr.Groups {
				for _, id := range g {
					if id == b.ID {
						return nil, errors.New("la coppia e' in un girone: elimina prima il girone")
					}
				}
			}
		}
		for i := range st.Coppie {
			if st.Coppie[i].ID == b.ID {
				st.Coppie = append(st.Coppie[:i], st.Coppie[i+1:]...)
				break
			}
		}
		return &st, nil
	}))

	mux.HandleFunc("/api/params", api(func(r *http.Request) (interface{}, error) {
		var b PuntiParams
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if b.Vittoria <= 0 || b.Sconfitta < 0 || b.Sconfitta >= b.Vittoria || b.Mesi < 1 || b.Mesi > 60 {
			return nil, errors.New("valori non validi: la vittoria deve valere piu' della sconfitta e i mesi essere tra 1 e 60")
		}
		st.Params = b
		return &st, nil
	}))
	mux.HandleFunc("/api/torneo/chiudi", api(func(r *http.Request) (interface{}, error) {
		refresh()
		st.TorneoID++
		st.Draws = map[string]*Draw{}
		st.RRs = map[string]*RR{}
		st.Coppie = nil
		return &st, nil
	}))

	mux.HandleFunc("/api/logo", func(w http.ResponseWriter, r *http.Request) { imgUpload(w, r, "tclogo.png", 0) })
	mux.HandleFunc("/api/favicon", func(w http.ResponseWriter, r *http.Request) { imgUpload(w, r, "favicon.png", 128) })
	mux.HandleFunc("/api/logo/reset", func(w http.ResponseWriter, r *http.Request) { imgReset(w, r, "tclogo.png") })
	mux.HandleFunc("/api/favicon/reset", func(w http.ResponseWriter, r *http.Request) { imgReset(w, r, "favicon.png") })
	icon := func(ct string, get func() []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(get())
		}
	}
	mux.HandleFunc("/favicon.png", icon("image/png", func() []byte { return faviconPNG(128) }))
	mux.HandleFunc("/favicon.ico", icon("image/x-icon", faviconICO))
	mux.HandleFunc("/apple-touch-icon.png", icon("image/png", func() []byte { return faviconPNG(180) }))
	mux.HandleFunc("/apple-touch-icon-precomposed.png", icon("image/png", func() []byte { return faviconPNG(180) }))

	mux.HandleFunc("/api/backup", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, err := backupZip()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="backup_tc_salemi_`+time.Now().Format("2006-01-02")+`.zip"`)
		w.Write(b)
	})
	mux.HandleFunc("/api/restore", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "metodo non consentito", http.StatusMethodNotAllowed)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 40<<20))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if err := restoreZip(data); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, &st)
	})

	mux.HandleFunc("/pubblico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.Write([]byte(pubHTML))
	})
	mux.HandleFunc("/pubblico/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/pubblico", http.StatusFound)
	})
	mux.HandleFunc("/api/pub", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pd := buildPub()
		b, _ := json.Marshal(pd)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.Write(b)
	})
}

// ---------- logo e favicon ----------

func jsonErr(w http.ResponseWriter, code int, msg string) {
	b, _ := json.Marshal(map[string]string{"error": msg})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	w.Write(b)
}

func resizeBox(src image.Image, dw, dh int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy0, sy1 := y*sh/dh, (y+1)*sh/dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < dw; x++ {
			sx0, sx1 := x*sw/dw, (x+1)*sw/dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var rr, gg, bb, aa, n uint64
			for sy := sy0; sy < sy1 && sy < sh; sy++ {
				for sx := sx0; sx < sx1 && sx < sw; sx++ {
					cr, cg, cb, ca := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					rr, gg, bb, aa, n = rr+uint64(cr), gg+uint64(cg), bb+uint64(cb), aa+uint64(ca), n+1
				}
			}
			if n == 0 {
				continue
			}
			rr, gg, bb, aa = rr/n, gg/n, bb/n, aa/n
			if aa > 0 {
				rr, gg, bb = rr*0xffff/aa, gg*0xffff/aa, bb*0xffff/aa
			}
			dst.SetNRGBA(x, y, color.NRGBA{R: uint8(rr >> 8), G: uint8(gg >> 8), B: uint8(bb >> 8), A: uint8(aa >> 8)})
		}
	}
	return dst
}

func limitSize(img image.Image, max int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= max && h <= max {
		return img
	}
	if w >= h {
		return resizeBox(img, max, h*max/w)
	}
	return resizeBox(img, w*max/h, max)
}

func fitSquare(img image.Image, size int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := size, size
	if w >= h {
		dh = h * size / w
	} else {
		dw = w * size / h
	}
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	sc := resizeBox(img, dw, dh)
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	ox, oy := (size-dw)/2, (size-dh)/2
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			out.SetNRGBA(ox+x, oy+y, sc.NRGBAAt(x, y))
		}
	}
	return out
}

func cropLeftSquare(img image.Image) image.Image {
	b := img.Bounds()
	h := b.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, h, h))
	for y := 0; y < h; y++ {
		for x := 0; x < h; x++ {
			out.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

func faviconSource() image.Image {
	if b, err := os.ReadFile(filepath.Join(dataDir, "favicon.png")); err == nil && len(b) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(b)); err == nil {
			return img
		}
	}
	if img, _, err := image.Decode(bytes.NewReader(logoBytes())); err == nil {
		bd := img.Bounds()
		if bd.Dx() > bd.Dy()*3/2 {
			return cropLeftSquare(img)
		}
		return img
	}
	return nil
}

func faviconPNG(size int) []byte {
	if img := faviconSource(); img != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, fitSquare(img, size)) == nil {
			return buf.Bytes()
		}
	}
	return logoDefault
}

func faviconBytes() []byte { return faviconPNG(128) }

func faviconICO() []byte {
	const size = 64
	p := faviconPNG(size)
	n, off := uint32(len(p)), uint32(22)
	var b bytes.Buffer
	b.Write([]byte{0, 0, 1, 0, 1, 0, size, size, 0, 0, 1, 0, 32, 0})
	b.Write([]byte{byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24), byte(off), byte(off >> 8), byte(off >> 16), byte(off >> 24)})
	b.Write(p)
	return b.Bytes()
}

func imgUpload(w http.ResponseWriter, r *http.Request, name string, square int) {
	if r.Method != http.MethodPost {
		http.Error(w, "metodo non consentito", http.StatusMethodNotAllowed)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil || len(data) == 0 {
		jsonErr(w, 400, "file non ricevuto")
		return
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		jsonErr(w, 400, "immagine non valida: usa un file PNG, JPG o GIF")
		return
	}
	var out image.Image
	if square > 0 {
		out = fitSquare(img, square)
	} else {
		out = limitSize(img, 800)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	mu.Lock()
	defer mu.Unlock()
	path := filepath.Join(dataDir, name)
	if err := os.WriteFile(path+".tmp", buf.Bytes(), 0644); err != nil {
		jsonErr(w, 500, "impossibile salvare il file: "+err.Error())
		return
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		jsonErr(w, 500, "impossibile salvare il file: "+err.Error())
		return
	}
	refresh()
	writeJSON(w, 200, &st)
}

func imgReset(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		http.Error(w, "metodo non consentito", http.StatusMethodNotAllowed)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	os.Remove(filepath.Join(dataDir, name))
	refresh()
	writeJSON(w, 200, &st)
}

package wire

// Poll is an /api/poll body that passed the validating pass (brief S-13 4.4, 5.5).
type Poll struct {
	b body

	BoxUID             string
	AllowRemoteControl bool // only the JSON value true is consent
}

// Result is one decoded element of results: what a box reports about a command it was handed.
type Result struct {
	ID      int64
	OK      Value // Int 1 for true, Int 0 for false, Null for anything else
	Message Value // text(2000), multi-line
}

// ParsePoll checks a whole /api/poll body. results may be absent or null (empty); a list of more
// than Limits.Rows[KindResult] entries, or another type, refuses the body.
func ParsePoll(data []byte, opt Options) (*Poll, Refusal) {
	p := &Poll{}
	if r := p.Parse(data, opt); r != RefNone {
		return nil, r
	}
	return p, RefNone
}

// Parse is ParsePoll into a Poll that is used again (see Ingest.Parse).
func (p *Poll) Parse(data []byte, opt Options) Refusal {
	p.clear()
	b := &p.b
	r := b.parse(data, pollFields, opt)
	if r == RefNone && !b.uidOK {
		r = RefBoxUID
	}
	if r != RefNone {
		p.clear()
		return r
	}
	p.BoxUID = string(b.uid[:b.uidLen])
	p.AllowRemoteControl = b.flags[flagRemote]
	return RefNone
}

func (p *Poll) clear() {
	gen := p.b.gen + 1
	*p = Poll{}
	p.b.gen = gen
}

// Stats are the counts of the validating pass.
func (p *Poll) Stats() *Stats { return &p.b.stats }

// ResultIter walks results.
type ResultIter struct{ it listIter }

// Results starts at the first result.
func (p *Poll) Results() ResultIter { return ResultIter{p.b.iter(KindResult)} }

// Next decodes the next result with a usable id into res; false at the end.
func (ri *ResultIter) Next(res *Result) bool {
	if !ri.it.next() {
		return false
	}
	v := &ri.it.b.vals
	*res = Result{ID: v[reID].I, OK: v[reOK], Message: v[reMessage]}
	return true
}

// Complete reports, after Next returned false, that the whole list was walked (see
// SpeedIter.Complete).
func (ri *ResultIter) Complete() bool { return ri.it.complete() }

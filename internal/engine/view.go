package engine

import "slices"

// View — то, что можно отдать этому участнику.
// Игрок не получает слой мастера, чужие скрытые токены и содержимое чужих досок.
// На закрытой, но разрешённой доске остаются только id и название: по ним рисуется полоса досок.
func View(st State, actor Member) State {
	Normalize(&st)
	if actor.Master {
		return st
	}
	me := findPlayer(&st, actor.ID)
	out := st
	out.Boards = []Board{}
	if me == nil {
		return out
	}
	for _, b := range st.Boards {
		if !slices.Contains(me.Allowed, b.ID) {
			continue
		}
		if b.ID != me.Board {
			out.Boards = append(out.Boards, Board{ID: b.ID, Name: b.Name})
			continue
		}
		nb := b
		nb.Master = []Stroke{}
		nb.Tokens = make([]Token, 0, len(b.Tokens))
		for _, t := range b.Tokens {
			if !t.Hidden || t.Owner == me.ID {
				nb.Tokens = append(nb.Tokens, t)
			}
		}
		out.Boards = append(out.Boards, nb)
	}
	return out
}

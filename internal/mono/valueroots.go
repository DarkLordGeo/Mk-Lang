// Why: a const or var the build emits though no body may read it (a
// section clause keeps it linked) names functions through its value; each
// must be an instance, or codegen finds no symbol for the relocation.
//
// What: addValueRoots, the roots of one RootValue.
//
// How: the functions the item's value names, through every data relocation
// (relocFns), each become a root node, address taken, keyed and
// canonicalized as merge does a const's request; a function already a node
// only gains the flag. An IoTable entry of such a value is not deferred:
// the emitted data names it whether or not a body reads that field.

package mono

import "mk/internal/types"

// addValueRoots adds the functions item's value names as root nodes and
// returns level with the new ones appended.
func (c *collector) addValueRoots(level []int, item types.ItemID) []int {
	var v types.ConstID
	switch d := c.env.Items().Get(item).Decl.(type) {
	case *types.ConstDecl:
		if !d.HasValue {
			return level
		}
		v = d.Value
	case *types.GlobalDecl:
		if !d.HasValue {
			return level
		}
		v = d.Value
	default:
		ice("value root %s is neither a const nor a var", c.env.Items().Get(item).Key)
	}
	it := c.env.Items().Get(item)
	for _, f := range c.relocFns(v) {
		args := c.canonArgs(f.fn.Args)
		r := request{item: f.fn.Item, args: args, generics: len(args), addrTaken: true}
		if c.rejectSharedBeforeFailAt(it.Span, "in "+it.Key.String(), r) {
			continue
		}
		k := keyOf(c.env, f.fn.Item, args)
		if i, ok := c.index[k.Text]; ok {
			c.nodes[i].inst.AddrTaken = true
			c.tg.userRoots = append(c.tg.userRoots, i)
			continue
		}
		fn := c.lits.item(f.fn.Item, args)
		var depth uint32
		if len(args) > 0 {
			depth = 1 // a generic instance is one level below its root
		}
		i := len(c.nodes)
		c.add(&node{parent: -1, root: i, count: 1, inst: Instance{Key: k, Item: fn, Args: args, Generics: len(args),
			Depth: depth, AddrTaken: true, CPU: c.ownCPU(fn)}})
		c.tg.userRoots = append(c.tg.userRoots, i)
		level = append(level, i)
	}
	return level
}

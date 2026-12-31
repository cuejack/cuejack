package appkit

// The briar's table: the hand-placed centre lines of the approval's bond,
// from the canvas. Two sizes, each with
// three windings round the card and what a rejection adds to each. A strand is one line from
// its root to its tip; everything else (outline, light, thorns, crossings,
// pieces) is computed from it (bond.go).
//
// Points are x, y and the level there: -1 behind the card, 0 to 2 on it, a
// higher one passing over a lower one. In a 36 x 48 card the logo takes x 9 to
// 27, y 15 to 33, in an 18 x 24 one half of that.

// briarStrand is one strand: its width and the seed of its slow swell; where
// it is thicker (nodes); the ends of the stretch where it is two irons
// twisted; its way; its thorns. A side shoot has its root on the first strand.
type briarStrand struct {
	width, seed        float64
	root, nodes, twist []spot
	way                []wayPoint
	thorns             []thornAt
}

type spot struct{ x, y float64 }

// wayPoint is one point of a way (at) or a bend outside an edge (round).
type wayPoint struct {
	x, y float64
	z    int
	bend *bend
}

// thornAt is a thorn near x, y on one side of its strand (1 or -1), len long.
type thornAt struct{ x, y, side, len float64 }

// briarForm is a winding: its strands, the first one whole, then its side
// shoots; more is what a rejection winds round the card as well.
type briarForm struct{ strands, more []briarStrand }

// briarForms are the windings by card size: [0] at 36 x 48, [1] at 18 x 24.
var briarForms = [2][3]briarForm{
	{
		// Three wraps round the lower half, left to right; the crossings gather at
		// the lower left.
		{
			strands: []briarStrand{
				{
					width: 2.2, seed: .4,
					nodes: []spot{{9, 38}, {20, 39}},
					twist: []spot{{22, 37.6}, {29, 34.6}},
					way: []wayPoint{
						at(12, 28, -1), at(4, 27.6, -1), round('L', 26.3, 36.3, 3.6, -1, 0, .5), at(4.4, 36.4, 0), at(10, 38, 0), at(18, 40.4, 0),
						at(26, 41.4, 0), at(31.4, 41.8, 0), round('R', 43.6, 34, 2.9, 0, -1, -.4), at(30, 34, -1), at(14, 39.4, -1), at(4, 40, -1),
						round('L', 38.2, 46.8, 3.9, -1, 2, .2), at(5, 45.4, 2), at(11, 43, 2), at(18, 39.8, 2), at(25, 36.4, 2), at(30.4, 33.8, 2),
						round('R', 35.1, 24.7, 2.9, 2, -1, -.6), at(30, 26.6, -1), at(20, 32, -1), at(9, 41, -1), round('B', 3.5, 12.7, 3.3, -1, 1, .6),
						at(12.4, 43.4, 1), at(14.2, 39, 1), at(16.8, 35.8, 1), at(19.4, 35.4, 1), at(20.2, 37, 1), at(19, 38.2, 1),
					},
					thorns: []thornAt{
						{-1.5, 33, 1, 1.8}, {6, 37, -1, 2.2}, {8, 37.5, 1, 1.7}, {13, 39, -1, 2.3}, {23, 41.6, 1, 1.9}, {28, 42.8, -1, 1.6},
						{39.4, 41, 1, 1.8}, {-2.6, 45, -1, 2.2}, {8, 44.2, 1, 1.9}, {15, 41.2, -1, 2.4}, {31, 33.4, 1, 1.7}, {39.6, 29, -1, 1.5},
						{8, 50.6, 1, 1.4}, {13, 41, -1, 1.6}, {15.4, 37, 1, 1.3}, {18.4, 35.2, -1, 1.1}, {20.2, 36.6, 1, .8},
					},
				},
				{
					width: 1.05, seed: 1.2,
					root: []spot{{18, 40.4}},
					way: []wayPoint{
						at(18, 40.4, 0), at(20.6, 43.6, 0), at(23.6, 45, 0), at(25, 44.2, 0),
					},
					thorns: []thornAt{
						{21, 44, 1, 1}, {23.6, 45, -1, .8},
					},
				},
				{
					width: 1, seed: 2.1,
					root: []spot{{25, 36.4}},
					way: []wayPoint{
						at(25, 36.4, 2), at(26, 33.2, 2), at(28.4, 31.6, 2), at(29.8, 32.2, 2),
					},
					thorns: []thornAt{
						{27, 32.2, -1, .8},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.75, seed: 3.1,
					way: []wayPoint{
						at(30, 12, -1), at(35, 6, -1), round('R', 2.7, 12.3, 3.2, -1, 1, .6), at(32, 11.4, 1), at(26, 12, 1), at(17, 12.6, 1),
						at(9, 13, 1), at(4, 14.2, 1), round('L', 12.7, 21.5, 3.6, 1, -1, .5), at(4, 20, -1),
					},
					thorns: []thornAt{
						{28, 11.8, 1, 1.6}, {22, 12.2, -1, 1.8}, {13, 12.8, 1, 1.4}, {6, 13.6, -1, 1.3},
					},
				},
				{
					width: 1.6, seed: .9,
					way: []wayPoint{
						at(30, 30, -1), at(34, 28, -1), round('R', 29.9, 19.9, 2.7, -1, 2, -.4), at(33.6, 19, 2), at(31.4, 12, 2), at(31.6, 6, 2),
						at(32.6, 3.6, 2), round('T', 33.8, 25.2, 3.9, 2, -1, .2), at(26, 6, -1),
					},
					thorns: []thornAt{
						{32.6, 16, -1, 1.4}, {31.4, 10, 1, 1.5}, {32, 5, -1, 1.2},
					},
				},
			},
		},
		// Three wraps round the upper right corner; the last pass crosses the card
		// above the logo and hooks at the left edge.
		{
			strands: []briarStrand{
				{
					width: 2.15, seed: 1.6,
					nodes: []spot{{22, 6}, {27, 8}},
					twist: []spot{{19.4, 7.6}, {11.4, 9.8}},
					way: []wayPoint{
						at(16, 12, -1), at(10, 6, -1), round('T', 7.8, 17.8, 3, -1, 0, -.4), at(19.8, 4, 0), at(23.6, 8.4, 0), at(28, 13.6, 0),
						at(32, 18.4, 0), round('R', 17.6, 27.4, 3.8, 0, -1, -.3), at(32, 24, -1), at(32.6, 12, -1), at(33.4, 5, -1), round('T', 34, 25, 3.1, -1, 1, .5),
						at(25.8, 4.6, 1), at(27.8, 10.4, 1), at(29.8, 17, 1), at(31.6, 23.6, 1), round('R', 26.4, 36.4, 3.5, 1, -1, .4),
						at(33, 33, -1), at(30, 16, -1), round('R', 14, 4, 3, -1, 2, .2), at(31, 5.6, 2), at(26, 6.2, 2), at(20, 7.4, 2),
						at(12, 9.6, 2), at(6, 11.4, 2), at(2.8, 13.8, 2), at(2, 16.4, 2), at(3.4, 18, 2), at(4.8, 17, 2),
					},
					thorns: []thornAt{
						{12, -3, 1, 1.7}, {21.6, 6.2, -1, 2.2}, {25.6, 10.8, 1, 1.8}, {30, 16, -1, 2}, {39.6, 22, 1, 1.6}, {29, -3, -1, 1.8},
						{26.8, 7.4, 1, 2.3}, {28.8, 13.6, -1, 1.6}, {30.8, 20.4, 1, 1.9}, {39.4, 31, -1, 2}, {39, 8, 1, 1.6}, {28.4, 5.8, -1, 2.1},
						{23, 6.8, 1, 1.7}, {16, 8.6, -1, 1.9}, {8, 11, 1, 1.5}, {3.6, 12.6, -1, 1.1}, {2, 16, 1, .8},
					},
				},
				{
					width: 1, seed: .7,
					root: []spot{{12, 9.6}},
					way: []wayPoint{
						at(12, 9.6, 2), at(11, 6.2, 2), at(12.2, 4, 2), at(13.6, 4.2, 2),
					},
					thorns: []thornAt{
						{11.2, 7, -1, .9}, {12.2, 4.2, 1, .7},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.75, seed: 2.2,
					way: []wayPoint{
						at(6, 30, -1), at(2, 28, -1), round('L', 29.3, 18.9, 2.9, -1, 1, -.6), at(4, 19.6, 1), at(5.6, 16.4, 1), at(7, 12, 1),
						at(10.4, 8.6, 1), at(18, 8, 1), at(22.4, 9.4, 1),
					},
					thorns: []thornAt{
						{5, 17.6, 1, 1.6}, {7, 12.4, -1, 1.6}, {12, 8.4, 1, 1.4}, {18, 8, -1, 1.2},
					},
				},
				{
					width: 1.6, seed: 1.1,
					way: []wayPoint{
						at(6, 38, -1), at(2, 40, -1), round('L', 38.4, 47.6, 3.3, -1, 0, .6), at(5, 46.6, 0), at(12, 46.4, 0), at(20, 46, 0),
						at(25, 45.4, 0), round('B', 24.2, 34.4, 2.6, 0, -1, .3), at(30, 44, -1),
					},
					thorns: []thornAt{
						{8, 46.6, -1, 1.4}, {15, 46.4, 1, 1.5}, {22, 45.8, -1, 1.3},
					},
				},
			},
		},
		// Three steep wraps round the lower left corner: a spine of bends up the
		// left edge, two at the foot.
		{
			strands: []briarStrand{
				{
					width: 2.05, seed: 2.7,
					nodes: []spot{{3.6, 28.6}, {7, 37}},
					twist: []spot{{12, 41.4}, {19, 43.2}},
					way: []wayPoint{
						at(8, 26, -1), at(2, 18, -1), round('L', 16.4, 25.8, 3.7, -1, 0, -.2), at(3.2, 28, 0), at(6.2, 34, 0), at(9.2, 40.2, 0),
						at(11.6, 45.4, 0), round('B', 10.6, 20.4, 3, 0, -1, .5), at(16, 44, -1), at(6, 27, -1), round('L', 27.5, 36.3, 3.4, -1, 1, -.6),
						at(5, 36.6, 1), at(11, 39.8, 1), at(17.6, 43, 1), at(22.6, 46, 1), round('B', 23.1, 33.1, 2.7, 1, -1, .2), at(27, 44, -1),
						at(10, 40, -1), at(3, 40.4, -1), round('L', 37.6, 46.8, 3.9, -1, 2, -.4), at(6, 44.4, 2), at(11, 42, 2), at(15.6, 38.4, 2),
						at(17.6, 35.4, 2), at(16.8, 33.6, 2), at(15.2, 34.2, 2),
					},
					thorns: []thornAt{
						{-2.6, 19.6, 1, 1.7}, {2.6, 26.4, 1, 1.9}, {5, 31.4, -1, 2.3}, {7.6, 37, 1, 1.7}, {10.4, 42.8, -1, 2.1}, {17.4, 51, 1, 1.6},
						{-2.4, 31, -1, 1.9}, {8, 38.4, -1, 2.1}, {14.2, 41.6, 1, 1.7}, {20.4, 44.8, -1, 2.2}, {29.4, 51.2, 1, 1.8}, {-2.2, 44, -1, 1.6},
						{8.6, 43.4, 1, 1.6}, {13.6, 40.2, -1, 1.4}, {16.6, 37.4, 1, 1.1}, {17.4, 34.6, -1, .8},
					},
				},
				{
					width: 1, seed: 1.4,
					root: []spot{{3.2, 28}},
					way: []wayPoint{
						at(3.2, 28, 0), at(6, 27, 0), at(7.4, 25, 0), at(7, 23.6, 0),
					},
					thorns: []thornAt{
						{6, 26.8, 1, .9}, {7.4, 24.6, -1, .8},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.75, seed: 1.9,
					way: []wayPoint{
						at(30, 38, -1), at(34, 40, -1), round('R', 38.4, 47.4, 3.8, -1, 1, -.3), at(32, 46.4, 1), at(28, 43, 1), at(24, 40.8, 1),
						at(19.6, 40.4, 1),
					},
					thorns: []thornAt{
						{31, 45.6, 1, 1.6}, {26, 41.6, -1, 1.6},
					},
				},
				{
					width: 1.6, seed: .6,
					way: []wayPoint{
						at(30, 30, -1), at(34, 27, -1), round('R', 27.9, 18.3, 3.1, -1, 1, .7), at(32, 19, 1), at(29.4, 14, 1), at(27.6, 8, 1),
						at(27, 4, 1), round('T', 25.4, 34, 3.5, 1, -1, -.5), at(32, 6, -1),
					},
					thorns: []thornAt{
						{31, 17, -1, 1.4}, {28.4, 11, 1, 1.4}, {27.2, 6, -1, 1.2},
					},
				},
			},
		},
	},
	{
		// One loop below the card.
		{
			strands: []briarStrand{
				{
					width: 1.35, seed: .5,
					nodes: []spot{{6, 21.2}},
					way: []wayPoint{
						at(6, 19, -1), at(1, 19, -1), round('L', 18.1, 23.5, 1.9, -1, 0, .3), at(4, 22.4, 0), at(8, 21.2, 0), at(12, 19.6, 0),
						at(15.4, 18, 0), round('R', 19, 13.6, 1.9, 0, -1, -.3), at(15, 17, -1), at(13, 20, -1), round('B', 15.9, 8.7, 2.7, -1, 1, .3),
						at(9.6, 21.6, 1), at(7.8, 18.8, 1), at(5.4, 16.8, 1), at(3.4, 16.6, 1), at(2.6, 18.2, 1), at(3.4, 19.6, 1),
					},
					thorns: []thornAt{
						{-1.6, 20, 1, 1}, {5, 22, -1, 1.1}, {10, 20.4, 1, 1.2}, {13.6, 18.8, -1, 1}, {19.6, 16, 1, 1}, {12.4, 26.4, -1, 1},
						{8.6, 20.2, 1, 1}, {6.4, 17.6, -1, .9}, {3, 17, 1, .7},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.1, seed: 2.6,
					way: []wayPoint{
						at(14, 8, -1), at(16, 6.4, -1), round('R', 7.3, 1.9, 1.8, -1, 1, -.3), at(14.4, 3.4, 1), at(10, 4.8, 1), at(6, 4.8, 1),
						at(4.2, 5.8, 1),
					},
					thorns: []thornAt{
						{12, 4.2, 1, 1}, {7.4, 4.8, -1, 1},
					},
				},
			},
		},
		// One loop above it.
		{
			strands: []briarStrand{
				{
					width: 1.3, seed: 1.3,
					nodes: []spot{{9, 3}},
					way: []wayPoint{
						at(3, 8, -1), at(3, 2, -1), round('T', 2.5, 8.9, 2.5, -1, 0, -.3), at(9.8, 2.6, 0), at(13, 5.2, 0), at(15.6, 7.6, 0),
						round('R', 7.6, 14.2, 1.5, 0, -1, .3), at(16, 8, -1), at(14.6, 3, -1), round('T', 15.5, 9.1, 2.4, -1, 1, -.5),
						at(10, 2.6, 1), at(8.6, 5, 1), at(6.2, 6.2, 1), at(4.6, 5.4, 1), at(4.8, 3.6, 1), at(6.2, 2.8, 1),
					},
					thorns: []thornAt{
						{5.6, -2.6, 1, 1}, {11.4, 3.8, -1, 1.1}, {14.4, 6.4, 1, 1}, {19.6, 11, -1, 1}, {12.4, -3, 1, 1}, {9.4, 3.8, -1, 1},
						{7, 6, 1, .8},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.1, seed: 1.6,
					way: []wayPoint{
						at(4, 14, -1), at(1, 16, -1), round('L', 17, 22.4, 1.8, -1, 1, .3), at(4, 22.6, 1), at(8, 22.6, 1), at(12, 22.2, 1),
						at(13.6, 21.4, 1),
					},
					thorns: []thornAt{
						{6, 22.6, -1, 1}, {10.4, 22.4, 1, .9},
					},
				},
			},
		},
		// A steep one at the left.
		{
			strands: []briarStrand{
				{
					width: 1.3, seed: 2.2,
					nodes: []spot{{2.8, 16}},
					way: []wayPoint{
						at(5, 14, -1), at(1, 9.4, -1), round('L', 8.4, 14.8, 1.5, -1, 0, .3), at(2.6, 15.6, 0), at(4.4, 19, 0), at(6.2, 22, 0),
						round('B', 6.2, 12.6, 2.5, 0, -1, -.3), at(8, 20, -1), at(2, 17.4, -1), round('L', 17.1, 22.5, 1.9, -1, 1, .3),
						at(5, 20.6, 1), at(9.4, 19.2, 1), at(12.4, 17.8, 1), at(13.8, 16.2, 1), at(13, 15, 1),
					},
					thorns: []thornAt{
						{-1.6, 11, 1, 1}, {3.4, 17.4, -1, 1.1}, {5.4, 20.6, 1, 1.1}, {9.6, 26.4, -1, 1}, {-1.6, 19.6, 1, 1}, {7.2, 20, -1, 1},
						{11, 18.6, 1, 1}, {13.8, 16, -1, .8},
					},
				},
			},
			more: []briarStrand{
				{
					width: 1.1, seed: .8,
					way: []wayPoint{
						at(14, 14, -1), at(16, 12.6, -1), round('R', 12.9, 7.5, 1.8, -1, 1, -.3), at(15.4, 8.4, 1), at(15, 11, 1), at(14.8, 14.6, 1),
						at(14.4, 17, 1), at(13.6, 18, 1),
					},
					thorns: []thornAt{
						{15, 11.6, 1, 1}, {14.6, 15, -1, 1},
					},
				},
			},
		},
	},
}

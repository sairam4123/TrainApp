package worlds

import (
	"fmt"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/units"
	tm "trainapp/worlds/templates"
)

const (
	msVmLineSpeed   = 110 // assumed: no published sectional speed found
	msVmYardTurnout = 15
	// msVmPf is the platform length where OpenStreetMap maps none, as at
	// TPJ - KKDI's crossing stations.
	msVmPf = units.Meters(450)
)

// BuildMsVmDoubleLineWorld builds the Chennai Egmore - Villupuram main line,
// 158 km: a double line with left-hand running, the upper line Down (MS to
// VM) and the lower Up, with a third line below the Up one from Tambaram to
// Chengalpattu, signalled both ways. The suburban pair, the EMUs' stations
// and nine stations south of Chengalpattu are left out. D, U and 3 below are
// the lines' mains, and T a loop with no platform:
//
//	MS    PF1, PF2, PF3, PF4 (D), PF5 (U), PF6, PF7, PF8, PF9
//	MBM, GDY, STM, TLM  PF4 (D), PF3 (U); no points
//	TBM   PF10, PF9, PF8, PF7 (D), T2, PF6, PF5 (U), T1, PF4 (3, to the VM side)
//	VDR   PF3 (D), PF2 (U), PF1 (3); no points
//	GI    PF1 (D), T2, PF3 (U), PF4 (3)
//	SKL   T4, PF2 (D), PF1 (U), PF3 (3)
//	CGL   PF7, PF6 (D), PF5, PF4 (U), PF3 (3, to the MS side), PF2, PF1
//	KGZ   T3, PF2 (D), PF1 (U), T4
//	MMK   PF3, PF2 (D), PF1 (U), T4
//	MLMR  PF4, PF3 (D), PF2, PF1 (U)
//	OLA   T3, PF1 (D), T4, PF2 (U), T5
//	TMV   T3, PF1 (D), PF2 (U)
//	MTL   T3, PF1 (D), PF2 (U), T4
//	PEI   T3, PF2 (D), PF1 (U), T4
//	VVN   T3, PF1 (D), PF2 (U), T4
//	MYP   T4, PF3 (D), T5, PF2 (U), T6, goods loop Gd1
//	VM    PF7, PF6, PF5 (D), PF4 (U), PF3, PF2, PF1
//
// The Arakkonam line meets CGL at its MS end, on PF2; AJJ is an entry point
// on it, a track at the world's edge for the trains that come in from there.
//
// The two lines have a scissors crossover in each throat at MS, TBM, CGL and
// VM; the Up and third lines have one at TBM, GI, SKL and CGL, and the third
// and Arakkonam lines one at CGL. There are none elsewhere. The tracks and
// their order are OpenStreetMap's; the crossovers, the signals, about one a
// kilometre to CGL and one a stretch between real stations beyond, and some
// platform numbers are assumed. Which tracks share a platform (Beside) is
// OpenStreetMap's too, left out where it draws no platforms. See docs/trainapp/ms_vm/plan.md.
func BuildMsVmDoubleLineWorld() *infra.World {
	world := &infra.World{}
	world.Init(infra.WorldData{
		DefaultSwMaxSpeed: units.KMPH(30),
		DefaultPfMaxSpeed: units.KMPH(50),
		DefaultSwLength:   units.M(100),
		DefaultPfLength:   units.M(800),
		DefaultRouteSpeed: units.KMPH(msVmLineSpeed),
	})
	const x = tm.CrossScissors
	main := func(no string, length units.Meters) tm.Track {
		return tm.Track{PfNo: no, Length: length, Straight: true, Kmph: msVmLineSpeed}
	}
	yardMain := func(no string, length units.Meters) tm.Track {
		return tm.Track{PfNo: no, Length: length, Straight: true}
	}
	loop := func(no string) tm.Track { return tm.Track{PfNo: no} }

	// a station's throats, their lines top to bottom, and how many lanes
	// below the first of them each line is drawn
	type throat struct {
		pts   []*infra.TrackPoint
		lanes []int
	}
	type stn struct {
		code       ids.StnCode
		west, east throat
	}
	build := func(code ids.StnCode, name string, layout tm.Layout, tracks ...tm.Track) stn {
		west, east, err := tm.BuildStation(world, code, name, layout, tracks...)
		if err != nil {
			panic(err)
		}
		var straight []int
		for i, t := range tracks {
			if t.Straight {
				straight = append(straight, i)
			}
		}
		lanes := func(mains []int) []int {
			if mains == nil {
				mains = straight
			}
			var out []int
			for _, m := range mains {
				out = append(out, m-mains[0])
			}
			return out
		}
		return stn{code, throat{west, lanes(layout.WestMains)}, throat{east, lanes(layout.EastMains)}}
	}

	ms := build("MS", "Chennai Egmore",
		tm.Layout{Edge: "W", TurnoutKmph: msVmYardTurnout, EastCrossovers: []string{x}},
		tm.Pf("1", 391).Beside("1/2"), tm.Pf("2", 411).Beside("1/2"), tm.Pf("3", 356).Beside("3/4"),
		yardMain("4", 637).Beside("3/4"), yardMain("5", 614).Beside("5/6"),
		tm.Pf("6", 712).Beside("5/6"), tm.Pf("7", 593).Beside("7/8"), tm.Pf("8", 594).Beside("7/8"), tm.Pf("9", 544),
	)
	mbm := build("MBM", "Mambalam", tm.Layout{}, main("4", 592).Beside("3/4"), main("3", 592).Beside("3/4"))
	gdy := build("GDY", "Guindy", tm.Layout{}, main("4", 484).Beside("3/4"), main("3", 484).Beside("3/4"))
	stm := build("STM", "St Thomas Mount", tm.Layout{}, main("4", 278).Beside("3/4"), main("3", 278).Beside("3/4"))
	tlm := build("TLM", "Tirusulam", tm.Layout{}, main("4", 299).Beside("3/4"), main("3", 299).Beside("3/4"))
	// PF7 to PF10 and T2 hang off the Down line, PF4 to PF6 and T1 off the Up:
	// each reaches the other's only over a crossover. To the VM side PF4 is on
	// the third line, a crossover from the Up. PF9 and PF10 are not on the
	// map: as long as PF7 and PF8
	tbm := build("TBM", "Tambaram",
		tm.Layout{TurnoutKmph: msVmYardTurnout, WestMains: []int{3, 6},
			WestCrossovers: []string{x}, EastCrossovers: []string{x, x}},
		tm.Pf("10", 590), tm.Pf("9", 590), tm.Pf("8", 590).Beside("7/8"),
		main("7", 590).Beside("7/8"), tm.Track{PfNo: "2", Join: tm.JoinAbove},
		tm.Track{PfNo: "6", Length: 562, Join: tm.JoinBelow}.Beside("5/6"), main("5", 562).Beside("5/6"),
		tm.Track{PfNo: "1", Join: tm.JoinAbove}, main("4", 337),
	)
	vdr := build("VDR", "Vandalur", tm.Layout{}, main("3", msVmPf), main("2", msVmPf), main("1", msVmPf))
	upThird := tm.Layout{WestCrossovers: []string{tm.CrossNone, x}, EastCrossovers: []string{tm.CrossNone, x}}
	gi := build("GI", "Guduvancheri", upThird,
		main("1", msVmPf), loop("2"), main("3", msVmPf), main("4", msVmPf))
	skl := build("SKL", "Singaperumalkoil", upThird,
		loop("4"), main("2", 289).Beside("1/2"), main("1", 285).Beside("1/2", "1/3"), main("3", 252).Beside("1/3"))
	cgl := build("CGL", "Chengalpattu Jn",
		tm.Layout{TurnoutKmph: msVmYardTurnout, WestMains: []int{1, 3, 4, 5}, EastMains: []int{1, 3},
			WestCrossovers: []string{x, x, x}, EastCrossovers: []string{x}},
		tm.Pf("7", 545).Beside("6/7"), main("6", 545).Beside("6/7"), tm.Pf("5", 613).Beside("4/5"), main("4", 613).Beside("4/5"),
		main("3", 626).Beside("2/3"), tm.Pf("2", 626).Beside("2/3"), tm.Pf("1", 771),
	)
	kgz := build("KGZ", "Karunguzhi", tm.Layout{}, loop("3"), main("2", msVmPf), main("1", msVmPf), loop("4"))
	mmk := build("MMK", "Madurantakam", tm.Layout{}, tm.Pf("3", msVmPf), main("2", msVmPf), main("1", msVmPf), loop("4"))
	mlmr := build("MLMR", "Melmaruvathur", tm.Layout{}, tm.Pf("4", 616).Beside("3/4"), main("3", 616).Beside("3/4"), tm.Pf("2", 620).Beside("1/2"), main("1", 620).Beside("1/2"))
	ola := build("OLA", "Olakur", tm.Layout{}, loop("3"), main("1", msVmPf), loop("4"), main("2", msVmPf), loop("5"))
	tmv := build("TMV", "Tindivanam", tm.Layout{}, loop("3"), main("1", msVmPf), main("2", msVmPf))
	mtl := build("MTL", "Mailam", tm.Layout{}, loop("3"), main("1", msVmPf), main("2", msVmPf), loop("4"))
	pei := build("PEI", "Perani", tm.Layout{}, loop("3"), main("2", msVmPf), main("1", msVmPf), loop("4"))
	vvn := build("VVN", "Vikravandi", tm.Layout{}, loop("3"), main("1", msVmPf), main("2", msVmPf), loop("4"))
	myp := build("MYP", "Mundiyampakkam", tm.Layout{},
		loop("4"), main("3", msVmPf), loop("5"), main("2", msVmPf), loop("6"), tm.Track{Siding: "Gd1"})
	vm := build("VM", "Villupuram Jn",
		tm.Layout{Edge: "E", TurnoutKmph: msVmYardTurnout, WestCrossovers: []string{x}},
		tm.Pf("7", 551).Beside("6/7"), tm.Pf("6", 551).Beside("6/7"), yardMain("5", 589).Beside("4/5"), yardMain("4", 589).Beside("4/5"),
		tm.Pf("3", 602).Beside("2/3"), tm.Pf("2", 602).Beside("2/3"), tm.Pf("1", 614),
	)

	// km are measured along the map's track
	for _, leg := range []struct {
		from, to     stn
		fromKm, toKm float64
		blocks       int
	}{
		{ms, mbm, 0, 6.81, 7},
		{mbm, gdy, 6.81, 10.59, 4},
		{gdy, stm, 10.59, 12.76, 2},
		{stm, tlm, 12.76, 16.75, 4},
		{tlm, tbm, 16.75, 24.73, 8},
		{tbm, vdr, 24.73, 30.08, 5},
		{vdr, gi, 30.08, 35.96, 6},
		{gi, skl, 35.96, 47.16, 11},
		{skl, cgl, 47.16, 55.50, 9},
		{cgl, kgz, 55.50, 76.45, 4},
		{kgz, mmk, 76.45, 80.09, 1},
		{mmk, mlmr, 80.09, 91.17, 2},
		{mlmr, ola, 91.17, 109.69, 4},
		{ola, tmv, 109.69, 121.12, 2},
		{tmv, mtl, 121.12, 130.42, 1},
		{mtl, pei, 130.42, 139.11, 2},
		{pei, vvn, 139.11, 145.62, 1},
		{vvn, myp, 145.62, 152.20, 1},
		{myp, vm, 152.20, 158.36, 1},
	} {
		name := "mv" + title(leg.from.code) + title(leg.to.code)
		length := units.KM(leg.toKm-leg.fromKm) - units.M(1000)
		from, to := leg.from.east, leg.to.west
		tm.DoubleLine(world, name, [2]*infra.TrackPoint(from.pts), [2]*infra.TrackPoint(to.pts), length, leg.blocks)
		if len(from.pts) > 2 {
			tm.SingleLine(world, name+"L3", from.pts[2], to.pts[2], length, leg.blocks)
		}
		// a line whose neighbours are further apart at one end moves across
		// lanes on its first block
		for i, pt := range from.pts {
			for _, e := range world.TrackGraph.Edges {
				if e.From == pt {
					e.SetLanes(to.lanes[i] - from.lanes[i])
				}
			}
		}
	}
	ajj := build("AJJ", "Arakkonam line", tm.Layout{Edge: "W"}, main("1", 0))
	tm.SingleLine(world, "mvAjjCgl", ajj.east.pts[0], cgl.west.pts[3], units.KM(2), 1)
	// drawn from the left edge, so on a lane below MS's PF9
	for _, e := range world.TrackGraph.Edges {
		if e.From == ajj.east.pts[0] {
			e.SetLanes(-2)
		}
	}

	if err := world.Finalize(); err != nil {
		panic(fmt.Sprintf("BuildMsVmDoubleLineWorld: %v", err))
	}
	return world
}

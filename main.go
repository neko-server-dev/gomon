package main

import (
	"fmt"
	"log"
	"runtime"
	"sort"
	"strings"
	"time"

	ui "github.com/gizak/termui/v3"
	"github.com/gizak/termui/v3/widgets"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
)

type netState struct {
	lastRecv    uint64
	lastSent    uint64
	lastTime    time.Time
	recvRate    float64
	sentRate    float64
	primed      bool
	recvHistory []float64
	sentHistory []float64
}

func (s *netState) sample() {
	counters, err := gnet.IOCounters(false)
	if err != nil || len(counters) == 0 {
		return
	}
	c := counters[0]
	now := time.Now()
	if s.primed {
		dt := now.Sub(s.lastTime).Seconds()
		if dt >= 0.2 {
			s.recvRate = float64(c.BytesRecv-s.lastRecv) / dt
			s.sentRate = float64(c.BytesSent-s.lastSent) / dt
			s.recvHistory = pushBounded(s.recvHistory, s.recvRate, netHistorySize)
			s.sentHistory = pushBounded(s.sentHistory, s.sentRate, netHistorySize)
		}
	}
	s.lastRecv = c.BytesRecv
	s.lastSent = c.BytesSent
	s.lastTime = now
	s.primed = true
}

func pushBounded(buf []float64, v float64, max int) []float64 {
	buf = append(buf, v)
	if len(buf) > max {
		buf = buf[len(buf)-max:]
	}
	return buf
}

const (
	updateInterval  = time.Second
	netHistorySize  = 300
)

func main() {
	if err := ui.Init(); err != nil {
		log.Fatalf("failed to initialize termui: %v", err)
	}
	defer ui.Close()

	cpuGauges, err := buildCPUGauges()
	if err != nil {
		log.Fatalf("failed to build CPU gauges: %v", err)
	}

	memGauge := newGauge("Memory", ui.ColorMagenta)
	swapGauge := newGauge("Swap", ui.ColorYellow)

	mounts := listMountpoints()
	diskGauges := make([]*widgets.Gauge, 0, len(mounts))
	for _, m := range mounts {
		g := newGauge(fmt.Sprintf("Disk %s", m), ui.ColorBlue)
		diskGauges = append(diskGauges, g)
	}

	downSpark := widgets.NewSparkline()
	downSpark.LineColor = ui.ColorGreen
	downSpark.TitleStyle.Fg = ui.ColorGreen

	upSpark := widgets.NewSparkline()
	upSpark.LineColor = ui.ColorMagenta
	upSpark.TitleStyle.Fg = ui.ColorMagenta

	netGroup := widgets.NewSparklineGroup(downSpark, upSpark)
	netGroup.Title = "Network"
	netGroup.BorderStyle.Fg = ui.ColorCyan
	netGroup.TitleStyle.Fg = ui.ColorWhite

	ns := &netState{}
	ns.sample()

	help := widgets.NewParagraph()
	help.Text = " [q] quit   [Ctrl+C] quit "
	help.Border = false
	help.TextStyle.Fg = ui.ColorWhite

	w, h := ui.TerminalDimensions()
	grid := buildGrid(w, h, cpuGauges, memGauge, swapGauge, diskGauges, netGroup, help)

	update := func() {
		updateCPU(cpuGauges)
		updateMemory(memGauge)
		updateSwap(swapGauge)
		updateDisks(mounts, diskGauges)
		ns.sample()
		updateNetwork(netGroup, ns)
		ui.Render(grid)
	}

	update()

	uiEvents := ui.PollEvents()
	ticker := time.NewTicker(updateInterval).C
	for {
		select {
		case e := <-uiEvents:
			switch e.ID {
			case "q", "<C-c>":
				return
			case "<Resize>":
				payload := e.Payload.(ui.Resize)
				grid = buildGrid(payload.Width, payload.Height,
					cpuGauges, memGauge, swapGauge, diskGauges, netGroup, help)
				ui.Clear()
				ui.Render(grid)
			}
		case <-ticker:
			update()
		}
	}
}

func newGauge(title string, color ui.Color) *widgets.Gauge {
	g := widgets.NewGauge()
	g.Title = title
	g.BarColor = color
	g.BorderStyle.Fg = ui.ColorCyan
	g.TitleStyle.Fg = ui.ColorWhite
	g.LabelStyle.Fg = ui.ColorWhite
	return g
}

func buildCPUGauges() ([]*widgets.Gauge, error) {
	count, err := cpu.Counts(true)
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = 1
	}
	gs := make([]*widgets.Gauge, count)
	for i := 0; i < count; i++ {
		gs[i] = newGauge(fmt.Sprintf("CPU %d", i), ui.ColorGreen)
	}
	return gs, nil
}

func buildGrid(
	width, height int,
	cpuGauges []*widgets.Gauge,
	memGauge, swapGauge *widgets.Gauge,
	diskGauges []*widgets.Gauge,
	netGroup *widgets.SparklineGroup,
	help *widgets.Paragraph,
) *ui.Grid {
	grid := ui.NewGrid()
	grid.SetRect(0, 0, width, height)

	const cpuRowRatio = 0.45
	const midRowRatio = 0.27

	cpuMaxCols := pickMaxCols(width, 40, 80, 120)
	cpuCols := buildGaugeColumns(cpuGauges,
		int(float64(height)*cpuRowRatio), cpuMaxCols,
		"CPU", "  (no CPU info)")

	diskRegionWidth := width / 2
	diskMaxCols := pickMaxCols(diskRegionWidth, 25, 50, 80)
	diskCols := buildGaugeColumns(diskGauges,
		int(float64(height)*midRowRatio), diskMaxCols,
		"Disk", "  (no disks detected)")

	grid.Set(
		ui.NewRow(cpuRowRatio, cpuCols...),
		ui.NewRow(midRowRatio,
			ui.NewCol(0.5,
				ui.NewRow(0.5, memGauge),
				ui.NewRow(0.5, swapGauge),
			),
			ui.NewCol(0.5, ui.NewRow(1.0, diskCols...)),
		),
		ui.NewRow(0.25, netGroup),
		ui.NewRow(0.03, help),
	)
	return grid
}

func pickMaxCols(width, t1, t2, t3 int) int {
	switch {
	case width < t1:
		return 1
	case width < t2:
		return 2
	case width < t3:
		return 3
	default:
		return 4
	}
}

func buildGaugeColumns(
	gauges []*widgets.Gauge,
	sectionHeight, maxCols int,
	emptyTitle, emptyMessage string,
) []interface{} {
	if len(gauges) == 0 {
		p := widgets.NewParagraph()
		p.Title = emptyTitle
		p.Text = emptyMessage
		p.BorderStyle.Fg = ui.ColorCyan
		return []interface{}{ui.NewCol(1.0, p)}
	}

	const minGaugeRows = 3
	if sectionHeight < minGaugeRows {
		sectionHeight = minGaugeRows
	}
	maxPerCol := sectionHeight / minGaugeRows
	if maxPerCol < 1 {
		maxPerCol = 1
	}
	if maxCols < 1 {
		maxCols = 1
	}

	n := len(gauges)
	cols := (n + maxPerCol - 1) / maxPerCol
	if cols < 1 {
		cols = 1
	}
	if cols > maxCols {
		cols = maxCols
	}

	perCol := (n + cols - 1) / cols
	rowShare := 1.0 / float64(perCol)
	colWidth := 1.0 / float64(cols)

	items := make([]interface{}, 0, cols)
	for c := 0; c < cols; c++ {
		start := c * perCol
		if start >= n {
			break
		}
		end := start + perCol
		if end > n {
			end = n
		}
		rows := make([]interface{}, 0, perCol)
		for i := start; i < end; i++ {
			rows = append(rows, ui.NewRow(rowShare, gauges[i]))
		}
		for j := end - start; j < perCol; j++ {
			pad := widgets.NewParagraph()
			pad.Border = false
			rows = append(rows, ui.NewRow(rowShare, pad))
		}
		items = append(items, ui.NewCol(colWidth, rows...))
	}
	return items
}

func updateCPU(gs []*widgets.Gauge) {
	percents, err := cpu.Percent(0, true)
	if err != nil {
		return
	}
	for i, p := range percents {
		if i >= len(gs) {
			break
		}
		gs[i].Percent = clampPercent(p)
		gs[i].Label = fmt.Sprintf("%.1f%%", p)
		gs[i].BarColor = colorForUsage(p)
	}
}

func updateMemory(g *widgets.Gauge) {
	v, err := mem.VirtualMemory()
	if err != nil {
		return
	}
	g.Percent = clampPercent(v.UsedPercent)
	g.Title = fmt.Sprintf("Memory  %s / %s", humanBytes(v.Used), humanBytes(v.Total))
	g.Label = fmt.Sprintf("%.1f%%", v.UsedPercent)
	g.BarColor = colorForUsage(v.UsedPercent)
}

func updateSwap(g *widgets.Gauge) {
	s, err := mem.SwapMemory()
	if err != nil || s.Total == 0 {
		g.Title = "Swap"
		g.Percent = 0
		g.Label = "n/a"
		g.BarColor = ui.ColorYellow
		return
	}
	g.Percent = clampPercent(s.UsedPercent)
	g.Title = fmt.Sprintf("Swap  %s / %s", humanBytes(s.Used), humanBytes(s.Total))
	g.Label = fmt.Sprintf("%.1f%%", s.UsedPercent)
	g.BarColor = colorForUsage(s.UsedPercent)
}

func updateNetwork(g *widgets.SparklineGroup, s *netState) {
	if len(g.Sparklines) < 2 {
		return
	}
	down, up := g.Sparklines[0], g.Sparklines[1]
	if len(s.recvHistory) == 0 {
		down.Title = " Down  collecting..."
		up.Title = " Up    collecting..."
		down.Data = nil
		up.Data = nil
		return
	}
	down.Title = fmt.Sprintf(" Down  %s/s   (total %s)",
		humanBytes(uint64(s.recvRate)), humanBytes(s.lastRecv))
	up.Title = fmt.Sprintf(" Up    %s/s   (total %s)",
		humanBytes(uint64(s.sentRate)), humanBytes(s.lastSent))
	down.Data = append([]float64(nil), s.recvHistory...)
	up.Data = append([]float64(nil), s.sentHistory...)
}

func updateDisks(mounts []string, gs []*widgets.Gauge) {
	for i, m := range mounts {
		if i >= len(gs) {
			break
		}
		name := strings.TrimRight(m, `\/`)
		u, err := disk.Usage(m)
		if err != nil || u == nil || u.Total == 0 {
			gs[i].Title = fmt.Sprintf("Disk %s", name)
			gs[i].Percent = 0
			gs[i].Label = "n/a"
			continue
		}
		gs[i].Percent = clampPercent(u.UsedPercent)
		gs[i].Title = fmt.Sprintf("Disk %s  %s / %s",
			name, humanBytes(u.Used), humanBytes(u.Total))
		gs[i].Label = fmt.Sprintf("%.1f%%", u.UsedPercent)
		gs[i].BarColor = colorForUsage(u.UsedPercent)
	}
}

func listMountpoints() []string {
	parts, err := disk.Partitions(false)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	mounts := make([]string, 0, len(parts))
	for _, p := range parts {
		if shouldSkipPartition(p) {
			continue
		}
		if seen[p.Mountpoint] {
			continue
		}
		seen[p.Mountpoint] = true
		mounts = append(mounts, p.Mountpoint)
	}
	sort.Strings(mounts)
	return mounts
}

func shouldSkipPartition(p disk.PartitionStat) bool {
	fstype := strings.ToLower(p.Fstype)
	switch fstype {
	case "squashfs", "tmpfs", "devtmpfs", "overlay", "proc", "sysfs",
		"cgroup", "cgroup2", "devpts", "mqueue", "pstore", "fuse.gvfsd-fuse":
		return true
	}
	if runtime.GOOS != "windows" {
		mp := p.Mountpoint
		if strings.HasPrefix(mp, "/proc") ||
			strings.HasPrefix(mp, "/sys") ||
			strings.HasPrefix(mp, "/dev") ||
			strings.HasPrefix(mp, "/run") ||
			strings.HasPrefix(mp, "/snap") ||
			strings.HasPrefix(mp, "/var/lib/docker") {
			return true
		}
	}
	return false
}

func colorForUsage(p float64) ui.Color {
	switch {
	case p < 50:
		return ui.ColorGreen
	case p < 80:
		return ui.ColorYellow
	default:
		return ui.ColorRed
	}
}

func clampPercent(p float64) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return int(p + 0.5)
}

func humanBytes(b uint64) string {
	const unit = 1024.0
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	v := float64(b)
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.2f %s", v, units[i])
}

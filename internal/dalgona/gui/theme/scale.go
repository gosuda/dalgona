package theme

import "time"

type (
	Dp     float32
	Sp     float32
	Weight int
)

const (
	SizeCaption            Sp = 12
	SizeSmall              Sp = 13
	SizeLabel              Sp = 14
	SizeBody               Sp = 15
	InputTextSize          Sp = 16
	PanelCompactTextHeight Sp = 256
	SizeHeading            Sp = 22
	SizeTitle              Sp = 26
	SizeDisplay            Sp = 30
)

const (
	LeadingTight       float32 = 1
	LeadingBody        float32 = 1.5
	LeadingCode        float32 = 1.4
	LeadingCardTitle   float32 = 32.0 / 26
	LeadingCommand     float32 = 38.0 / 30
	LeadingDirectory   float32 = 20.0 / 13
	LeadingReason      float32 = 23.0 / 15
	LeadingLabel       float32 = 16.0 / 12
	LeadingQuestion    float32 = 27.0 / 22
	LeadingOption      float32 = 19.0 / 14
	LeadingDescription float32 = 17.0 / 13
)

const (
	WeightText    Weight = 400
	WeightTitle   Weight = 600
	WeightControl Weight = 650
	WeightStrong  Weight = 700
)

const (
	Space1 Dp = 4
	Space2 Dp = 8
	Space3 Dp = 12
	Space4 Dp = 16
	Space5 Dp = 20
	Space6 Dp = 24
	Space7 Dp = 28
	Space8 Dp = 32
)

const (
	RadiusDiffLine Dp = 3
	RadiusEdit     Dp = 4
	RadiusDecision Dp = 7
	RadiusTag      Dp = 8
	RadiusControl  Dp = 10
	RadiusCard     Dp = 12
	RadiusField    Dp = 14
)

const (
	BorderWidth   Dp = 1
	FocusWidth    Dp = 2
	FocusOffset   Dp = 2
	ControlHeight Dp = 36
	TargetMin     Dp = 24
)

const (
	FieldHeight           Dp = 60
	FieldActionHeight     Dp = 42
	TagHeight             Dp = 28
	TagMinWidth           Dp = 84
	DotSize               Dp = 6
	ThreadDotSize         Dp = 8
	CommandMinHeight      Dp = 112
	CommandMargin         Dp = 22
	CommandPaddingBlock   Dp = 18
	DirectoryMargin       Dp = 5
	ReasonMargin          Dp = 18
	DecisionHeight        Dp = 42
	DecisionPadding       Dp = 13
	PrimaryDecisionHeight Dp = 48
	QuietDecisionGap      Dp = 10
	QuestionMargin        Dp = 6
	OptionHeight          Dp = 54
	OptionPaddingBlock    Dp = 7
	OptionPaddingInline   Dp = 11
	OptionMarkColumn      Dp = 20
	OptionDescriptionRow  Dp = 17
	OptionGap             Dp = 9
	OptionMarkSize        Dp = 16
	SelectionBarWidth     Dp = 2
	OtherGap              Dp = 14
	QuestionActionWidth   Dp = 92
	QuestionActionHeight  Dp = 38
	MetaHeight            Dp = 26
	DiffLineHeight        Dp = 24
	DiffNumberWidth       Dp = 29
	DiffSignWidth         Dp = 17
	DiffPadding           Dp = 5
	TargetNoteWidth       Dp = 112
	ElapsedWidthChars        = 7
)

const (
	WindowDefaultWidth    Dp = 1280
	WindowDefaultHeight   Dp = 800
	WindowMinWidth        Dp = 320
	WindowMinHeight       Dp = 320
	RailDefault           Dp = 272
	RailMin               Dp = 200
	RailMax               Dp = 420
	TranscriptMaxWidth    Dp = 896
	ShellStackWidth       Dp = 832
	ThreadListStackCap    Dp = 288
	StatusCompactWidth    Dp = 640
	StatusDropFolderWidth Dp = 480
	StatusDropQueueWidth  Dp = 416
	StatusDropEffortWidth Dp = 256
	StatusDropMarkWidth   Dp = 192
	FollowDistance        Dp = 32
	RequestScrollStep     Dp = 48
	ModalMaxWidth         Dp = 1120
	IdleDockClearance     Dp = 96
	TitleBasis            Dp = 256
	BandMinWidth          Dp = 128
	DrawerDockWidth       Dp = 1120
	DrawerMinWidth        Dp = 360
	DrawerDefaultWidth    Dp = 440
	DrawerMaxWidth        Dp = 680
	WorkspaceMinWidth     Dp = 480
)

const (
	LeadingWrapped  float32 = 1.4
	RailMaxFraction float32 = 0.30
)

const (
	HeaderWideMaxHeight    Dp = 64
	HeaderCompactMaxHeight Dp = 80
	SmallHeaderHeight      Dp = 96
	SmallZoomHeaderHeight  Dp = 80
	SmallReadingHeight     Dp = 96
	SmallDockHeight        Dp = 128
	SmallZoomDockHeight    Dp = 144
	RequestToolbarHeight   Dp = 56
	RequestViewportHeight  Dp = 264
	RequestHeadingHeight   Dp = 88
	RequestEvidenceHeight  Dp = 64
	RequestFooterHeight    Dp = 112
)

const (
	ResizeEdgeWidth          Dp = 4
	ScrollTrackWidth         Dp = 10
	ScrollThumbWidth         Dp = 4
	ScrollThumbActiveWidth   Dp = 6
	ScrollInset              Dp = 2
	ScrollThumbMinLength     Dp = 28
	TerminalCursorWidth      Dp = 2
	TurnRailWidth            Dp = 18
	TurnRailTickWidth        Dp = 6
	TurnRailTickHeight       Dp = 2
	TurnRailActiveTickHeight Dp = 3
)

const (
	EmptyMarkSize        Dp = 48
	FolderPopoverWidth   Dp = 360
	TooltipMaxWidth      Dp = 320
	ChoiceRowHeight      Dp = 34
	SelectorWidth        Dp = 240
	SelectorMaxHeight    Dp = 220
	PaletteTopOffset     Dp = 72
	PaletteMaxWidth      Dp = 620
	PaletteListMaxHeight Dp = 320
	PaletteRowHeight     Dp = 38
	PanelCompactSpan     Dp = 256
	TopologyMinWidth     Dp = 480
	TopologyCanvasHeight Dp = 280
	FindBarWidth         Dp = 460
	FilePreviewHeight    Dp = 480
	ThumbnailHeight      Dp = 240
	FigureDefaultHeight  Dp = 180
	FigureMinHeight      Dp = 64
	FigureMaxHeight      Dp = 480
)

const (
	TrackingDisplay float32 = -0.022
	TrackingTitle   float32 = -0.015
	TrackingBody    float32 = -0.005
	TrackingCaption float32 = 0.01
)

const (
	MotionBreath             = 1800 * time.Millisecond
	MotionQuick              = 120 * time.Millisecond
	MotionEnter              = 180 * time.Millisecond
	BreathFloor      float32 = 0.4
	PressScale       float32 = 0.97
	EnterScale       float32 = 0.96
	EaseOutCurveX1   float32 = 0.22
	EaseOutCurveY1   float32 = 1
	EaseOutCurveX2   float32 = 0.36
	EaseOutCurveY2   float32 = 1
	EaseInOutCurveX1 float32 = 0.65
	EaseInOutCurveY1 float32 = 0
	EaseInOutCurveX2 float32 = 0.35
	EaseInOutCurveY2 float32 = 1
)

const (
	ChromeOpacity float32 = 0.95
	ChromeBlur    Dp      = 16
	ScrimOpacity  float32 = 0.8
)

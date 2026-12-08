package taxonomy

// FROZEN GOLDEN — the 73 rows exactly as pkg/gorag/schematics.go shipped them before the taxonomy replaced
// that generated Go source (commit 395b8c4). This is a fixture, not data: it is never regenerated and never
// "fixed" to match a change. Its whole job is to fail when the migration silently alters which picture an
// engineer is shown, so a diff here must be defended, not absorbed.
//
// Aliases are included because they decide whether the Canvas opens at all, and the part label because a
// renamed part breaks the frontend reticle map, which is keyed independently.

type legacyRow struct {
	part    string
	aliases []string
	image   string
	kind    string
}

// THREE ROWS WERE CORRECTED AGAINST THIS FREEZE, deliberately — see the CORRECTED comments below.
//
// The freeze exists so the taxonomy cannot silently regress the figures the hand-written registry already
// chose. It does not make those choices right. Three of them pointed at a figure whose own description
// never mentions the part, and the Canvas showed them to an engineer as that part's schematic:
//
//   CMOS Battery   -> a photograph of a punched knockout hole in a sheet-metal panel, from a LAN-cable
//                     upgrade sheet. The classifier returned part="cmos battery", confidence="high",
//                     why="photograph of a coin cell battery on a circuit board". There is no battery and
//                     no circuit board in the image.
//   Barcode Reader -> a cabling photo from the Pump Assembly Replacement sheet.
//   Relay          -> a PA-door wiring photo.
//
// Each replacement was chosen by reading the figure's independent description AND opening the image, not
// by trusting a label. Confidence could not have caught the originals: 310 of the 314 classifications came
// back "high", so the "high confidence only" gate filters nothing. That is tracked as follow-up work.

var legacyRegistry = []legacyRow{
	{part: "15-pin Serial Cable", aliases: []string{"15-pin serial cable"}, image: "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-004-083.jpg", kind: KindPhoto},
	{part: "Air Bag", aliases: []string{"air bag"}, image: "MAN_60028_TM-2_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-005-003.jpg", kind: KindPhoto},
	{part: "Backup Power Supply", aliases: []string{"backup power supply"}, image: "MAN_60043_ASPEN_2nd_Gen_Operation_Manual_Rev_1.0__CUSTOMER_-pdfimg-035-064.jpg", kind: KindPhoto},
	// CORRECTED (see the note at the top of this file): was a Pump Assembly figure.
	{part: "Barcode Reader", aliases: []string{"barcode reader"}, image: "Arbor_Barcode_Reader_Troubleshooting_Replacement_Rev_1-pdfimg-003-039.jpg", kind: KindPhoto},
	{part: "Barcode Reader Assembly", aliases: []string{"barcode reader assembly"}, image: "Arbor_Barcode_Reader_Troubleshooting_Replacement_Rev_1-pdfimg-013-156.jpg", kind: KindPhoto},
	{part: "Cable Jack", aliases: []string{"cable jack"}, image: "SW3.1_Upgrade_Instructions-pdfimg-005-018.jpg", kind: KindPhoto},
	{part: "Calibration Port", aliases: []string{"calibration port"}, image: "MAN-57_Matrix_Calibration_Procedure_v1.0-pdfimg-005-003.png", kind: KindPhoto},
	{part: "Cannula", aliases: []string{"cannula"}, image: "BIO_50038_Large_Volume_Electroloading_mRNA_into_imDC-pdfimg-005-054.jpg", kind: KindPhoto},
	{part: "CL-1.1 Processing Assembly", aliases: []string{"cl-1.1 processing assembly"}, image: "Attachment_60100_REV4_-_Arbor_Vine_Flow_Electroporation_System_Operating_Manual-pdfimg-011-032.jpg", kind: KindPhoto},
	{part: "CL-2", aliases: []string{"cl-2"}, image: "MAN_60035_SPRUCE_2nd_Gen_Operation_Manual_Rev_4.0__CUSTOMER_-pdfimg-044-540.jpg", kind: KindPhoto},
	{part: "CL-2 Flow Processing Assembly", aliases: []string{"cl-2 flow processing assembly"}, image: "Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electroporation_System_Operating_Manual-pdfimg-010-037.jpg", kind: KindPhoto},
	{part: "CL-2 Processing Assembly", aliases: []string{"cl-2 processing assembly"}, image: "MAN_60014_Acme_GT_Operation_Manual_Rev_5.0__CUSTOMER_-pdfimg-011-011.jpg", kind: KindPhoto},
	{part: "CL-2 Processing Chamber", aliases: []string{"cl-2 processing chamber"}, image: "MAN_60020_SPRUCE_CE_Operation_Manual_Rev_9.0__CUSTOMER_-pdfimg-044-062.jpg", kind: KindPhoto},
	// CORRECTED: was a punched knockout hole from a LAN-cable upgrade sheet.
	{part: "CMOS Battery", aliases: []string{"cmos battery", "cmos"}, image: "Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-013-049.jpg", kind: KindPhoto},
	{part: "Collection Bag", aliases: []string{"collection bag"}, image: "MAN_60014_Acme_GT_Operation_Manual_Rev_5.0__CUSTOMER_-pdfimg-041-050.jpg", kind: KindPhoto},
	{part: "Connector", aliases: []string{"connector"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points-pdfimg-003-008.jpg", kind: KindPhoto},
	{part: "Connectors", aliases: []string{"connectors"}, image: "MAN_60014_Acme_GT_Operation_Manual_Rev_5.0__CUSTOMER_-pdfimg-038-044.jpg", kind: KindPhoto},
	{part: "Cover Panel", aliases: []string{"cover panel"}, image: "Arbor_Cover_Aspen_-_Spruce_-_Ginkgo_Removal_Rev.1-pdfimg-001-004.jpg", kind: KindPhoto},
	{part: "Current Sensor", aliases: []string{"current sensor"}, image: "Arbor_Current_Sensor_Replacement_Rev_A-pdfimg-002-025.jpg", kind: KindPhoto},
	{part: "DAQ Board", aliases: []string{"daq board", "daq"}, image: "Arbor_DAQ_Board_Assy_Replacement_Rev_A-pdfimg-003-045.jpg", kind: KindPhoto},
	{part: "DAQ Board Connector", aliases: []string{"daq board connector"}, image: "Arbor_DAQ_Board_Assy_Replacement_Rev_A-pdfimg-003-056.jpg", kind: KindPhoto},
	{part: "Electrical Connection", aliases: []string{"electrical connection"}, image: "MAN_60016_VINE_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-018-020.jpg", kind: KindPhoto},
	{part: "Electrical Connections", aliases: []string{"electrical connections"}, image: "Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electroporation_System_Operating_Manual-pdfimg-067-465.jpg", kind: KindPhoto},
	{part: "Electroporation Buffer Bag", aliases: []string{"electroporation buffer bag"}, image: "Attachment_60068_REV11_-_Arbor_Ginkgo_Flow_Electroporation_System_Operating_Manual-pdfimg-012-051.jpg", kind: KindPhoto},
	{part: "ELI70-IPC Board", aliases: []string{"eli70-ipc board"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-002-026.jpg", kind: KindPhoto},
	{part: "EP Processing Chamber", aliases: []string{"ep processing chamber"}, image: "BIO_50038_Large_Volume_Electroloading_mRNA_into_imDC-pdfimg-006-056.jpg", kind: KindPhoto},
	{part: "Flow Pack", aliases: []string{"flow pack"}, image: "Guidance_for_Flow_PA_Stopping_Mid-Process-pdfimg-001-004.jpg", kind: KindPhoto},
	{part: "Flow Processing Assembly", aliases: []string{"flow processing assembly"}, image: "Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electroporation_System_Operating_Manual-pdfimg-009-031.jpg", kind: KindPhoto},
	{part: "Front Panel", aliases: []string{"front panel"}, image: "MAN_60035_SPRUCE_2nd_Gen_Operation_Manual_Rev_4.0__CUSTOMER_-pdfimg-025-034.jpg", kind: KindPhoto},
	{part: "Front Panel Mounting Plate", aliases: []string{"front panel mounting plate"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-006-096.jpg", kind: KindPhoto},
	{part: "Hall Effect Sensor", aliases: []string{"hall effect sensor"}, image: "Arbor_OC_Adapter_Replacement_Rev_1-pdfimg-003-068.jpg", kind: KindPhoto},
	{part: "HV Control Board", aliases: []string{"hv control board", "hv board"}, image: "Arbor_HV_Power_Supply_Assembly_Rev_B-pdfimg-002-155.jpg", kind: KindPhoto},
	{part: "LED Board", aliases: []string{"led board"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-009-036.png", kind: KindDrawing},
	{part: "Main Output Wires", aliases: []string{"main output wires"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-003-069.jpg", kind: KindPhoto},
	{part: "Microswitch", aliases: []string{"microswitch"}, image: "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-006-105.jpg", kind: KindPhoto},
	{part: "OC Adapter", aliases: []string{"oc adapter"}, image: "Arbor_OC_Adapter_Replacement_Rev_1-pdfimg-002-026.jpg", kind: KindPhoto},
	{part: "OC Adapter Assembly", aliases: []string{"oc adapter assembly"}, image: "Arbor_OC_Adapter_Replacement_Rev_1-pdfimg-006-096.jpg", kind: KindPhoto},
	{part: "OC Processing Assembly", aliases: []string{"oc processing assembly"}, image: "MAN_60043_ASPEN_2nd_Gen_Operation_Manual_Rev_1.0__CUSTOMER_-pdfimg-017-026.jpg", kind: KindPhoto},
	{part: "PA Door", aliases: []string{"pa door"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-007-113.jpg", kind: KindPhoto},
	{part: "PA Door Assembly", aliases: []string{"pa door assembly"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-001-004.jpg", kind: KindPhoto},
	{part: "Pinch Valve", aliases: []string{"pinch valve"}, image: "Guidance_for_Flow_PA_Stopping_Mid-Process-pdfimg-005-031.jpg", kind: KindPhoto},
	{part: "Power Button", aliases: []string{"power button"}, image: "Technical_Support_Guide_Rev.A_Customer_Troubleshooting-pdfimg-002-016.jpg", kind: KindPhoto},
	{part: "Power Cable", aliases: []string{"power cable"}, image: "Technical_Support_Guide_Rev.A-pdfimg-021-208.jpg", kind: KindPhoto},
	{part: "Power Module", aliases: []string{"power module"}, image: "MAN_60016_VINE_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-030-037.jpg", kind: KindPhoto},
	{part: "Power Supply", aliases: []string{"power supply"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points-pdfimg-002-001.jpg", kind: KindPhoto},
	{part: "Priming Station", aliases: []string{"priming station"}, image: "Bioanalyzer_2100_Manual-pdfimg-355-291.png", kind: KindPhoto},
	{part: "Processing Assembly", aliases: []string{"processing assembly"}, image: "MAN_60016_VINE_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-024-027.png", kind: KindDrawing},
	{part: "Processing Assembly Insertion Area", aliases: []string{"processing assembly insertion area"}, image: "Attachment_60068_REV11_-_Arbor_Ginkgo_Flow_Electroporation_System_Operating_Manual-pdfimg-018-082.jpg", kind: KindPhoto},
	{part: "Pump Arm", aliases: []string{"pump arm"}, image: "MAN_60038_GT_2nd_Gen_Flow_Transfection_System_Operation_Manual_Rev_1.0_-_CUSTOMER-pdfimg-048-382.jpg", kind: KindPhoto},
	{part: "Pump Assembly", aliases: []string{"pump assembly", "pump"}, image: "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-001-004.jpg", kind: KindPhoto},
	{part: "Pump Head", aliases: []string{"pump head"}, image: "Attachment_60100_REV4_-_Arbor_Vine_Flow_Electroporation_System_Operating_Manual-pdfimg-085-564.jpg", kind: KindPhoto},
	{part: "Pump Key", aliases: []string{"pump key"}, image: "MAN_60035_SPRUCE_2nd_Gen_Operation_Manual_Rev_4.0__CUSTOMER_-pdfimg-049-555.jpg", kind: KindPhoto},
	{part: "Pump Key Cables", aliases: []string{"pump key cables"}, image: "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-003-057.jpg", kind: KindPhoto},
	{part: "Pump Key Microswitch", aliases: []string{"pump key microswitch"}, image: "Arbor_Pump_Assembly_Replacement_Rev_1-pdfimg-006-103.jpg", kind: KindPhoto},
	// CORRECTED: was a PA-door wiring photo; now the schematic that labels DISCHARGE RELAY.
	{part: "Relay", aliases: []string{"relay"}, image: "Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-007-011.jpg", kind: KindDrawing},
	{part: "RGB LED Module Board", aliases: []string{"rgb led module board"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-009-037.jpg", kind: KindDrawing},
	{part: "SBC Board", aliases: []string{"sbc board", "sbc"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points_Rev._20250423-pdfimg-009-035.png", kind: KindDrawing},
	{part: "SBC Fan Cover", aliases: []string{"sbc fan cover"}, image: "Arbor_Barcode_Reader_Troubleshooting_Replacement_Rev_1-pdfimg-002-015.jpg", kind: KindPhoto},
	{part: "Screw Terminal", aliases: []string{"screw terminal"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points-pdfimg-004-009.jpg", kind: KindPhoto},
	{part: "Selector Lever", aliases: []string{"selector lever"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-008-127.jpg", kind: KindPhoto},
	{part: "Selector Shaft", aliases: []string{"selector shaft"}, image: "Arbor_PA_Door_Repair_Rev_A-pdfimg-011-162.jpg", kind: KindPhoto},
	{part: "Static Processing Assembly", aliases: []string{"static processing assembly"}, image: "MAN_60038_GT_2nd_Gen_Flow_Transfection_System_Operation_Manual_Rev_1.0_-_CUSTOMER-pdfimg-010-087.jpg", kind: KindPhoto},
	{part: "System Board 2", aliases: []string{"system board 2"}, image: "Arbor_System_Board_2_Replacement_Rev_A-pdfimg-001-021.jpg", kind: KindPhoto},
	{part: "Test Module", aliases: []string{"test module"}, image: "Guidance_for_Flow_PA_Stopping_Mid-Process-pdfimg-001-007.jpg", kind: KindPhoto},
	{part: "TM-1 Test Module", aliases: []string{"tm-1 test module", "tm-1"}, image: "Attachment_60100_REV4_-_Arbor_Vine_Flow_Electroporation_System_Operating_Manual-pdfimg-012-041.jpg", kind: KindPhoto},
	{part: "TM-2", aliases: []string{"tm-2"}, image: "Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electroporation_System_Operating_Manual-pdfimg-083-605.jpg", kind: KindPhoto},
	{part: "TM-2 Module", aliases: []string{"tm-2 module"}, image: "MAN_60038_GT_2nd_Gen_Flow_Transfection_System_Operation_Manual_Rev_1.0_-_CUSTOMER-pdfimg-060-444.jpg", kind: KindPhoto},
	{part: "TM-2 Test Module", aliases: []string{"tm-2 test module"}, image: "MAN_60028_TM-2_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-006-004.jpg", kind: KindPhoto},
	{part: "TM-2 Test/Training Module", aliases: []string{"tm-2 test/training module"}, image: "Attachment_60069_REV11_-_Arbor_Spruce_Flow_Electroporation_System_Operating_Manual-pdfimg-010-040.jpg", kind: KindPhoto},
	{part: "UPS", aliases: []string{"uninterruptible power supply", "ups"}, image: "MAN_60016_VINE_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-046-053.jpg", kind: KindPhoto},
	{part: "Vaccine Port", aliases: []string{"vaccine port"}, image: "BIO_50083_Sangamo_-_Large_Volume_mRNA_Flow_Transfection_Rev_1_0__MASTER__image1.png", kind: KindPhoto},
	{part: "VINED Processing Chamber", aliases: []string{"vined processing chamber"}, image: "MAN_60016_VINE_Operation_Manual_Rev_2.0__CUSTOMER_-pdfimg-030-036.jpg", kind: KindPhoto},
	{part: "Wire Assembly", aliases: []string{"wire assembly"}, image: "Instruction_Sheet-_Arbor_Power_up_inspection_points-pdfimg-002-002.jpg", kind: KindPhoto},
}

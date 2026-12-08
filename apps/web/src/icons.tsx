// Ratified icon set: Heroicons (see Docs/design/ui/detector-notices.md, components.md).
// This shim exposes the exact names + `size` prop the app already used, so the rest of the
// codebase stays icon-library-agnostic. Do NOT reintroduce lucide-react or ad-hoc glyphs —
// Heroicons is the project's icon system.
import type { ComponentProps, FC } from "react";
import {
  ArchiveBoxArrowDownIcon,
  ArrowDownOnSquareIcon,
  ArrowDownTrayIcon,
  ArrowPathIcon,
  ArrowUturnUpIcon,
  Bars3Icon,
  BookOpenIcon,
  CheckCircleIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClipboardDocumentIcon,
  Cog6ToothIcon,
  CommandLineIcon,
  CubeIcon,
  DocumentTextIcon,
  EnvelopeIcon,
  ExclamationTriangleIcon,
  EyeIcon,
  EyeSlashIcon,
  InformationCircleIcon,
  MagnifyingGlassMinusIcon,
  MagnifyingGlassPlusIcon,
  MoonIcon,
  PaperAirplaneIcon,
  SunIcon,
  PencilSquareIcon,
  LockClosedIcon,
  PlusIcon,
  ShareIcon,
  ShieldCheckIcon,
  SparklesIcon,
  StopIcon,
  TableCellsIcon,
  TrashIcon,
  UserCircleIcon,
  ViewfinderCircleIcon,
  XMarkIcon
} from "@heroicons/react/24/outline";

type SvgProps = ComponentProps<"svg">;
type IconProps = SvgProps & { size?: number };

function sized(Icon: FC<SvgProps>): FC<IconProps> {
  return ({ size = 20, width, height, ...rest }) => (
    <Icon width={width ?? size} height={height ?? size} aria-hidden {...rest} />
  );
}

// Names mirror the previous lucide imports; the mapping is to the closest Heroicon.
export const Archive = sized(ArchiveBoxArrowDownIcon);
export const BookOpen = sized(BookOpenIcon);
export const Check = sized(CheckIcon);
export const CheckCircle = sized(CheckCircleIcon);
export const ChevronDown = sized(ChevronDownIcon);
export const ChevronRight = sized(ChevronRightIcon);
export const Warning = sized(ExclamationTriangleIcon);
export const Cog = sized(Cog6ToothIcon);
export const CommandLine = sized(CommandLineIcon);
export const Copy = sized(ClipboardDocumentIcon);
export const Crosshair = sized(ViewfinderCircleIcon);
export const Cube = sized(CubeIcon);
export const Download = sized(ArrowDownTrayIcon);
export const Envelope = sized(EnvelopeIcon);
export const Eye = sized(EyeIcon);
export const EyeSlash = sized(EyeSlashIcon);
export const FileText = sized(DocumentTextIcon);
export const Info = sized(InformationCircleIcon);
export const ZoomIn = sized(MagnifyingGlassPlusIcon);
export const ZoomOut = sized(MagnifyingGlassMinusIcon);
export const LockClosed = sized(LockClosedIcon);
export const Menu = sized(Bars3Icon);
export const Moon = sized(MoonIcon);
export const Sun = sized(SunIcon);
export const ShieldCheck = sized(ShieldCheckIcon);
export const UserCircle = sized(UserCircleIcon);
export const Pencil = sized(PencilSquareIcon);
export const PullDown = sized(ArrowDownOnSquareIcon);
export const Plus = sized(PlusIcon);
export const RotateCcw = sized(ArrowPathIcon);
export const SendBack = sized(ArrowUturnUpIcon);
export const Send = sized(PaperAirplaneIcon);
export const Share = sized(ShareIcon);
export const Sparkles = sized(SparklesIcon);
export const Stop = sized(StopIcon);
export const TableCells = sized(TableCellsIcon);
export const Trash2 = sized(TrashIcon);
export const X = sized(XMarkIcon);

// The Patronus brand mark — a warded circle around a fourfold knot. This is the LOGO, not a UI glyph, so
// it is a legitimate custom SVG (the Heroicons-only rule governs interface icons). Monochrome: it inherits
// `currentColor` so it themes with its context, and preserves the source 700×610 aspect.
export const PatronusMark: FC<IconProps> = ({ size = 20, width, height, ...rest }) => (
  <svg width={width ?? size} height={height ?? size} viewBox="104 57 470 470" fill="currentColor" aria-hidden focusable="false" {...rest}>
    <g transform="translate(0,610) scale(0.1,-0.1)">
      <path d="M3250 5363 c-816 -63 -1546 -595 -1854 -1350 -238 -582 -218 -1235 55 -1793 219 -450 561 -793 1004 -1011 319 -156 613 -223 975 -223 212 0 343 17 545 69 860 221 1505 953 1620 1838 20 153 19 412 -1 569 -119 923 -825 1681 -1736 1862 -201 40 -415 54 -608 39z m361 -233 c492 -50 961 -290 1281 -654 206 -235 357 -524 432 -825 45 -181 51 -235 51 -486 -1 -222 -3 -250 -28 -368 -95 -447 -308 -816 -636 -1099 -507 -439 -1178 -590 -1821 -411 -532 148 -985 527 -1231 1028 -303 619 -256 1361 121 1935 403 612 1112 952 1831 880z" />
      <path d="M3382 4788 c-5 -7 -51 -95 -101 -196 l-92 -183 -105 100 c-179 171 -305 230 -506 239 -147 6 -235 -13 -359 -75 -254 -127 -410 -423 -371 -703 14 -98 49 -202 94 -278 18 -31 82 -106 141 -168 l109 -113 -194 -98 c-131 -67 -194 -104 -196 -116 -10 -53 2 -63 199 -162 l191 -97 -104 -106 c-58 -59 -121 -134 -140 -167 -245 -413 -31 -931 431 -1046 69 -17 105 -21 195 -17 201 9 340 75 506 242 52 53 98 96 102 96 4 0 51 -85 103 -190 134 -269 141 -268 276 3 50 100 93 184 95 186 2 2 50 -41 106 -96 115 -111 202 -168 323 -210 72 -25 93 -27 215 -27 119 0 144 3 215 27 112 37 198 90 280 173 83 83 135 169 172 279 24 71 27 96 27 215 0 122 -2 143 -27 215 -41 119 -95 201 -208 319 -56 59 -100 108 -98 110 2 2 86 45 187 95 193 96 216 116 193 160 -7 13 -86 58 -202 117 l-190 96 114 118 c99 101 121 130 161 211 77 156 95 313 56 478 -31 127 -89 231 -185 326 -89 89 -158 134 -267 173 -66 24 -86 26 -223 26 -139 1 -156 -1 -230 -27 -117 -41 -187 -88 -308 -206 -59 -57 -109 -102 -111 -100 -2 2 -43 83 -91 179 -48 96 -94 183 -103 193 -18 20 -65 23 -80 5z m1003 -374 c117 -30 197 -96 249 -204 27 -58 31 -75 31 -155 0 -135 -28 -188 -188 -352 l-125 -128 -100 68 c-55 37 -132 97 -171 133 -71 66 -187 212 -232 292 l-24 43 125 123 c128 126 178 160 265 182 68 17 101 17 170 -2z m-1675 -31 c50 -25 93 -61 188 -155 l122 -124 -67 -99 c-85 -127 -238 -280 -363 -364 l-94 -63 -137 139 c-161 164 -182 203 -182 338 0 99 26 173 85 240 83 94 159 126 293 122 79 -2 99 -6 155 -34z m-122 -1672 c166 -114 266 -214 374 -376 l60 -90 -129 -125 c-167 -164 -206 -185 -348 -185 -87 0 -107 3 -155 26 -77 37 -131 87 -167 156 -41 76 -56 160 -43 237 16 101 52 159 183 293 66 68 124 123 129 123 5 0 49 -27 96 -59z m1895 -69 c161 -163 182 -203 182 -342 0 -87 -3 -101 -32 -161 -39 -79 -102 -140 -181 -177 -49 -23 -70 -27 -152 -27 -139 0 -179 21 -342 182 -70 70 -128 130 -128 134 0 4 27 48 60 97 75 112 181 227 280 302 78 59 169 120 180 120 3 0 63 -58 133 -128z" />
    </g>
  </svg>
);

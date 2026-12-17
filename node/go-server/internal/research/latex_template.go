// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

// latexPreamble is the document preamble for research reports.
// Uses Adobe Source font family with teal accent color matching RigRun's theme.
// NOTE: All literal %% in this template are doubled because this is passed to fmt.Sprintf.
// The 4 format verbs are: %s (header title), %s (page title), %s (date), %d (source count).
const latexPreamble = `\documentclass[11pt,letterpaper]{article}

%% ---- Geometry & Layout ----
\usepackage[margin=0.9in,top=1.1in,bottom=0.9in,headheight=22pt]{geometry}
\usepackage{parskip}
\setlength{\parindent}{0pt}
\setlength{\parskip}{0.45em}

%% ---- Fonts (Adobe Source family) ----
\usepackage[utf8]{inputenc}
\usepackage[T1]{fontenc}
\usepackage[default]{sourceserifpro}
\usepackage[scaled=0.95]{sourcesanspro}
\usepackage[scaled=0.88]{sourcecodepro}
\usepackage{microtype}
\usepackage{setspace}
\setstretch{1.15}

%% ---- Colors ----
\usepackage[dvipsnames]{xcolor}
\definecolor{rigrunteal}{HTML}{4DACB0}
\definecolor{rigrundeep}{HTML}{14474A}
\definecolor{rigruntext}{HTML}{2D3436}
\definecolor{rigrunfooter}{HTML}{788A84}
\definecolor{rigruncite}{HTML}{2F7D80}
\definecolor{rigrunlight}{HTML}{E8F5F5}
\definecolor{rigrunbg}{HTML}{F7FAFA}
\definecolor{rigrunwarm}{HTML}{F5F0EB}
\definecolor{rigrunsection}{HTML}{14474A}
\definecolor{rigrunaccent}{HTML}{367C80}
\definecolor{rigruntablerow}{HTML}{F0F7F7}
\definecolor{rigruntablehead}{HTML}{E0EFEF}

%% ---- Hyperlinks ----
\usepackage[colorlinks=true,linkcolor=rigrundeep,urlcolor=rigruncite,citecolor=rigruncite]{hyperref}
\urlstyle{same}

%% ---- Headers & Footers ----
\usepackage{fancyhdr}
\usepackage{lastpage}
\pagestyle{fancy}
\fancyhf{}
\fancyhead[L]{\small\sffamily\color{rigrunfooter}\textsc{RigRun Research}}
\fancyhead[R]{\small\sffamily\color{rigrunfooter}%s}
\fancyfoot[C]{\small\sffamily\color{rigrunfooter}Page \thepage\ of \pageref{LastPage}}
\renewcommand{\headrulewidth}{0.4pt}
\renewcommand{\headrule}{\hbox to\headwidth{\color{rigrunteal}\leaders\hrule height \headrulewidth\hfill}}
\renewcommand{\footrulewidth}{0pt}

%% ---- Section Styling ----
\usepackage{titlesec}
\titleformat{\section}
  {\Large\bfseries\sffamily\color{rigrunsection}}
  {\thesection}{0.8em}{}
  [\vspace{2pt}{\color{rigrunteal}\titlerule[0.6pt]}]
\titleformat{\subsection}
  {\large\bfseries\sffamily\color{rigrundeep}}
  {\thesubsection}{0.6em}{}
\titleformat{\subsubsection}
  {\normalsize\bfseries\sffamily\color{rigrundeep!85}}
  {\thesubsubsection}{0.5em}{}
\titlespacing*{\section}{0pt}{2em}{0.8em}
\titlespacing*{\subsection}{0pt}{1.5em}{0.5em}
\titlespacing*{\subsubsection}{0pt}{1em}{0.3em}

%% ---- Table of Contents Styling ----
\usepackage{tocloft}
\renewcommand{\cftsecfont}{\sffamily\bfseries\color{rigrundeep}}
\renewcommand{\cftsubsecfont}{\sffamily\color{rigruntext}}
\renewcommand{\cftsecpagefont}{\sffamily\bfseries\color{rigrunteal}}
\renewcommand{\cftsubsecpagefont}{\sffamily\color{rigruntext}}
\renewcommand{\cftsecleader}{\cftdotfill{\cftdotsep}}
\renewcommand{\cftdot}{\color{rigrunteal!40}.}
\setlength{\cftbeforesecskip}{0.5em}
\setlength{\cftbeforesubsecskip}{0.15em}

%% ---- Lists ----
\usepackage{enumitem}
\setlist[itemize]{leftmargin=1.5em,itemsep=0.2em,topsep=0.4em}
\setlist[enumerate]{leftmargin=1.5em,itemsep=0.2em,topsep=0.4em}
\setlist[itemize,1]{label={\color{rigrunteal}\textbullet}}
\setlist[itemize,2]{label={\color{rigrunteal!60}\textendash}}

%% ---- Tables ----
\usepackage{booktabs}
\usepackage{array}
\usepackage{colortbl}
\usepackage{tabularx}

%% ---- Graphics & Decorations ----
\usepackage{graphicx}
\usepackage{tikz}
\usetikzlibrary{calc}

%% ---- Colored Boxes ----
\usepackage[most]{tcolorbox}

%% Executive Summary box
\newtcolorbox{execbox}{
  enhanced,
  colback=rigrunlight,
  colframe=rigrunlight,
  boxrule=0pt,
  borderline west={3pt}{0pt}{rigrunteal},
  arc=0pt,
  left=14pt,right=14pt,top=12pt,bottom=12pt,
  fontupper=\color{rigruntext},
  before skip=1em,
  after skip=1.2em,
}

%% Key Takeaways box
\newtcolorbox{keybox}{
  enhanced,
  colback=rigrunbg,
  colframe=rigrunteal,
  boxrule=0.5pt,
  arc=4pt,
  left=12pt,right=12pt,top=10pt,bottom=10pt,
  fonttitle=\bfseries\sffamily\color{rigrunsection},
  title={\raisebox{-0.1em}{\large\color{rigrunteal}$\diamond$}\hspace{0.5em}Key Takeaways},
  coltitle=rigrunsection,
  attach boxed title to top left={yshift=-3mm,xshift=6mm},
  boxed title style={colback=white,colframe=white,boxrule=0pt,sharp corners},
  before skip=1.5em,
  after skip=1em,
}

%% Blockquote box
\newtcolorbox{bquotebox}{
  enhanced,
  colback=rigrunwarm,
  colframe=rigrunwarm,
  boxrule=0pt,
  borderline west={2.5pt}{0pt}{rigrunteal!60},
  arc=0pt,
  left=10pt,right=10pt,top=6pt,bottom=6pt,
  fontupper=\itshape\color{rigruntext!85},
  before skip=0.8em,
  after skip=0.8em,
}

%% Methodology box (Feature 5: Enhanced Deep Research)
\newtcolorbox{methodbox}{
  enhanced,
  colback=rigrunbg,
  colframe=rigrunaccent,
  boxrule=0.4pt,
  arc=3pt,
  left=12pt,right=12pt,top=10pt,bottom=10pt,
  fonttitle=\bfseries\sffamily\color{rigrunsection},
  title={\raisebox{-0.1em}{\color{rigrunaccent}$\triangleright$}\hspace{0.5em}Research Methodology},
  coltitle=rigrunsection,
  attach boxed title to top left={yshift=-3mm,xshift=6mm},
  boxed title style={colback=white,colframe=white,boxrule=0pt,sharp corners},
  before skip=1.2em,
  after skip=1em,
}

%% Credibility legend box (Feature 5: Enhanced Deep Research)
\newtcolorbox{credlegendbox}{
  enhanced,
  colback=rigrunlight,
  colframe=rigrunlight,
  boxrule=0pt,
  borderline west={2.5pt}{0pt}{rigrunaccent},
  arc=0pt,
  left=12pt,right=12pt,top=8pt,bottom=8pt,
  fontupper=\small\color{rigruntext},
  before skip=0.8em,
  after skip=0.8em,
}

%% Follow-up questions box (Feature 5: Enhanced Deep Research)
\newtcolorbox{followupbox}{
  enhanced,
  colback=rigrunbg,
  colframe=rigrunteal!50,
  boxrule=0.4pt,
  arc=3pt,
  left=12pt,right=12pt,top=10pt,bottom=10pt,
  fonttitle=\bfseries\sffamily\color{rigrunsection},
  title={\raisebox{-0.1em}{\color{rigrunteal}$\rightarrow$}\hspace{0.5em}Suggested Follow-Up Research},
  coltitle=rigrunsection,
  attach boxed title to top left={yshift=-3mm,xshift=6mm},
  boxed title style={colback=white,colframe=white,boxrule=0pt,sharp corners},
  before skip=1.5em,
  after skip=1em,
}

%% ---- Code ----
\usepackage{listings}
\lstset{
  basicstyle=\small\ttfamily\color{rigruntext},
  breaklines=true,
  frame=single,
  rulecolor=\color{rigrunteal!20},
  backgroundcolor=\color{rigrunbg},
  xleftmargin=6pt,
  xrightmargin=6pt,
  aboveskip=0.8em,
  belowskip=0.8em,
  framexleftmargin=4pt,
  numberstyle=\tiny\color{rigrunfooter},
}

%% ---- Footnotes for citations ----
\usepackage[bottom,hang]{footmisc}
\setlength{\footnotemargin}{0.6em}
\renewcommand{\footnoterule}{\kern -3pt {\color{rigrunteal!30}\hrule width 3in height 0.3pt} \kern 2.6pt}
\renewcommand{\thefootnote}{\color{rigruncite}\arabic{footnote}}

\begin{document}

%%%% ---- TITLE PAGE ----
\thispagestyle{empty}

%% Full-bleed header band and accents
\begin{tikzpicture}[remember picture,overlay]
  %% Dark teal header block
  \fill[rigrunsection] (current page.north west) rectangle ([yshift=-4.5cm]current page.north east);
  %% Teal accent stripe below header
  \fill[rigrunteal] ([yshift=-4.5cm]current page.north west) rectangle ([yshift=-4.6cm]current page.north east);
  %% Decorative triangle (top-right)
  \fill[rigrunteal!20] ([xshift=-6cm,yshift=-1cm]current page.north east)
    -- ([yshift=-1cm]current page.north east)
    -- ([xshift=-6cm,yshift=-4.5cm]current page.north east) -- cycle;
  %% Bottom accent bar
  \fill[rigrunteal] (current page.south west) rectangle ([yshift=3pt]current page.south east);
\end{tikzpicture}

%% RigRun branding in header band
\vspace*{-0.8cm}
\begin{center}
  {\Large\sffamily\bfseries\color{white}\textsc{RigRun}\hspace{0.3em}{\color{rigrunteal!60}Research}}
\end{center}

\vspace{3.2cm}

%% Report title
\begin{center}
  {\fontsize{28}{36}\selectfont\bfseries\sffamily\color{rigrundeep} %s}\\[0.8cm]
  {\color{rigrunteal}\rule{0.4\textwidth}{0.8pt}}\\[1.8cm]
  {\large\sffamily\color{rigrunfooter} Research Report}\\[0.3cm]
  {\normalsize\sffamily\color{rigrunfooter} %s}\\[0.3cm]
  {\normalsize\sffamily\color{rigrunteal}\textbf{%d sources analyzed}}
\end{center}

\vfill

\begin{center}
  {\small\sffamily\color{rigrunfooter}\textit{This report was generated using automated research tools.\\
  All findings should be verified through primary sources before operational use.}}
\end{center}

\vspace{0.5cm}

\newpage

%% Styled Table of Contents
\renewcommand{\contentsname}{%%
  \Large\bfseries\sffamily\color{rigrunsection}Table of Contents%%
}
\tableofcontents
\vspace{-0.5em}
{\color{rigrunteal}\rule{\textwidth}{0.6pt}}

\newpage

`

// latexPostamble closes the document.
const latexPostamble = `
\end{document}
`

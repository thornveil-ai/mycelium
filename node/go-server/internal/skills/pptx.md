---
id: builtin_pptx
name: PowerPoint Presentations
description: Create and edit PowerPoint presentations (.pptx) with design guidelines.
category: document
---
# PPTX Generation Skill (python-pptx)

Practical guide for generating PowerPoint presentations using python-pptx library.

## Library Import and Version

```python
from pptx import Presentation
from pptx.util import Inches, Pt
from pptx.enum.text import PP_ALIGN, MSO_ANCHOR
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE
from pptx.chart.data import CategoryChartData
from pptx.enum.chart import XL_CHART_TYPE, XL_LEGEND_POSITION

# Version: python-pptx 0.6.21+
# Install: pip install python-pptx
```

## Basic Presentation Creation

```python
# Create new presentation (default template)
prs = Presentation()

# Or use custom template
prs = Presentation('template.pptx')

# Add title slide
title_slide_layout = prs.slide_layouts[0]  # 0 = Title Slide
slide = prs.slides.add_slide(title_slide_layout)

# Set title and subtitle
title = slide.shapes.title
subtitle = slide.placeholders[1]
title.text = "OPERATION READINESS BRIEF"
subtitle.text = "Classified: UNCLASSIFIED\nDate: 15 FEB 2026"

# Save presentation
prs.save('briefing.pptx')
```

## Text Boxes and Formatting

```python
# Add blank slide
blank_layout = prs.slide_layouts[6]  # 6 = Blank
slide = prs.slides.add_slide(blank_layout)

# Add text box (left, top, width, height in Inches)
left = Inches(1)
top = Inches(1.5)
width = Inches(8)
height = Inches(1)
textbox = slide.shapes.add_textbox(left, top, width, height)
text_frame = textbox.text_frame

# Add text with formatting
p = text_frame.paragraphs[0]
p.text = "BOTTOM LINE UP FRONT (BLUF)"
p.font.size = Pt(24)
p.font.bold = True
p.font.color.rgb = RGBColor(255, 255, 255)  # White
p.alignment = PP_ALIGN.CENTER

# Add additional paragraphs
p2 = text_frame.add_paragraph()
p2.text = "Unit readiness: 92% (GREEN)"
p2.font.size = Pt(18)
p2.alignment = PP_ALIGN.LEFT
p2.space_before = Pt(12)
```

## Slide Layouts

```python
# Common slide layouts (index varies by template):
# 0: Title Slide
# 1: Title and Content
# 2: Section Header
# 3: Two Content
# 4: Comparison
# 5: Title Only
# 6: Blank

# Title and content slide
title_content_layout = prs.slide_layouts[1]
slide = prs.slides.add_slide(title_content_layout)
title = slide.shapes.title
body = slide.placeholders[1]

title.text = "PERSONNEL STATUS"
tf = body.text_frame
tf.text = "Current strength: 450/500"

# Add bullet points
p = tf.add_paragraph()
p.text = "Deployed: 75"
p.level = 1  # Indentation level

p = tf.add_paragraph()
p.text = "On leave: 25"
p.level = 1
```

## Tables on Slides

```python
# Add table (rows, cols, left, top, width, height)
rows = 4
cols = 3
left = Inches(1.5)
top = Inches(2)
width = Inches(7)
height = Inches(3)

table = slide.shapes.add_table(rows, cols, left, top, width, height).table

# Set column widths
table.columns[0].width = Inches(3)
table.columns[1].width = Inches(2)
table.columns[2].width = Inches(2)

# Header row
table.cell(0, 0).text = "System"
table.cell(0, 1).text = "Status"
table.cell(0, 2).text = "Readiness"

# Data rows
table.cell(1, 0).text = "Comms"
table.cell(1, 1).text = "GREEN"
table.cell(1, 2).text = "98%"

# Format cells
for row in range(rows):
    for col in range(cols):
        cell = table.cell(row, col)
        cell.text_frame.paragraphs[0].font.size = Pt(14)
        if row == 0:  # Header
            cell.fill.solid()
            cell.fill.fore_color.rgb = RGBColor(0, 51, 102)  # Navy
            cell.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
```

## Images and Shapes

```python
# Add image
img_path = 'unit_patch.png'
left = Inches(7)
top = Inches(0.5)
slide.shapes.add_picture(img_path, left, top, height=Inches(1))

# Add shape (rectangle)
left = Inches(1)
top = Inches(5)
width = Inches(2)
height = Inches(0.5)
shape = slide.shapes.add_shape(
    MSO_SHAPE.RECTANGLE, left, top, width, height
)
shape.fill.solid()
shape.fill.fore_color.rgb = RGBColor(34, 139, 34)  # Green
shape.text_frame.text = "READY"
shape.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
```

## Charts

```python
# Add chart slide
slide = prs.slides.add_slide(prs.slide_layouts[6])

# Bar chart
chart_data = CategoryChartData()
chart_data.categories = ['Jan', 'Feb', 'Mar', 'Apr']
chart_data.add_series('Readiness %', (85, 90, 88, 92))

x, y, cx, cy = Inches(1), Inches(2), Inches(8), Inches(4)
chart = slide.shapes.add_chart(
    XL_CHART_TYPE.COLUMN_CLUSTERED, x, y, cx, cy, chart_data
).chart

chart.has_legend = False
chart.chart_title.text_frame.text = "Monthly Readiness Trend"

# Pie chart
pie_data = CategoryChartData()
pie_data.categories = ['Ready', 'Degraded', 'Down']
pie_data.add_series('Status', (85, 10, 5))

chart = slide.shapes.add_chart(
    XL_CHART_TYPE.PIE, x, y, cx, cy, pie_data
).chart
chart.has_legend = True
chart.legend.position = XL_LEGEND_POSITION.RIGHT
```

## Military Briefing Conventions

```python
# BLUF (Bottom Line Up Front) - first content slide
def add_bluf_slide(prs, bluf_text):
    slide = prs.slides.add_slide(prs.slide_layouts[6])

    # Title
    title_box = slide.shapes.add_textbox(Inches(0.5), Inches(0.5), Inches(9), Inches(0.8))
    title_frame = title_box.text_frame
    p = title_frame.paragraphs[0]
    p.text = "BOTTOM LINE UP FRONT (BLUF)"
    p.font.size = Pt(32)
    p.font.bold = True
    p.alignment = PP_ALIGN.CENTER

    # Content
    content_box = slide.shapes.add_textbox(Inches(1), Inches(2), Inches(8), Inches(3))
    content_frame = content_box.text_frame
    p = content_frame.paragraphs[0]
    p.text = bluf_text
    p.font.size = Pt(20)
    p.alignment = PP_ALIGN.LEFT

# Status colors (military convention)
STATUS_COLORS = {
    'GREEN': RGBColor(34, 139, 34),    # Fully mission capable
    'AMBER': RGBColor(255, 191, 0),     # Degraded capability
    'YELLOW': RGBColor(255, 191, 0),    # Same as AMBER
    'RED': RGBColor(178, 34, 34),       # Not mission capable
    'GRAY': RGBColor(128, 128, 128),    # Unknown/Not applicable
    'BLUE': RGBColor(0, 102, 204),      # Training/Exercise
}

def add_status_indicator(slide, left, top, status):
    """Add a status box with appropriate color"""
    shape = slide.shapes.add_shape(
        MSO_SHAPE.RECTANGLE,
        Inches(left), Inches(top),
        Inches(1.2), Inches(0.4)
    )
    shape.fill.solid()
    shape.fill.fore_color.rgb = STATUS_COLORS.get(status.upper(), STATUS_COLORS['GRAY'])
    shape.line.color.rgb = RGBColor(0, 0, 0)
    shape.text_frame.text = status.upper()
    shape.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
    shape.text_frame.paragraphs[0].font.bold = True
    shape.text_frame.paragraphs[0].alignment = PP_ALIGN.CENTER
```

## Professional Color Palettes

```python
# Navy/Dark military theme
NAVY_PALETTE = {
    'primary': RGBColor(0, 51, 102),      # Dark navy
    'secondary': RGBColor(0, 102, 204),   # Medium blue
    'accent': RGBColor(255, 204, 0),      # Gold
    'background': RGBColor(240, 240, 240), # Light gray
    'text': RGBColor(33, 33, 33),         # Dark gray
    'white': RGBColor(255, 255, 255),
}

# Set slide background
def set_background(slide, color_rgb):
    background = slide.background
    fill = background.fill
    fill.solid()
    fill.fore_color.rgb = color_rgb

# Apply navy theme to slide
def apply_navy_theme(slide):
    set_background(slide, NAVY_PALETTE['background'])
```

## Complete Example: 5-Slide Readiness Briefing

```python
from pptx import Presentation
from pptx.util import Inches, Pt
from pptx.enum.text import PP_ALIGN
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE

def create_readiness_briefing():
    prs = Presentation()

    # Slide 1: Title
    slide = prs.slides.add_slide(prs.slide_layouts[0])
    title = slide.shapes.title
    subtitle = slide.placeholders[1]
    title.text = "UNIT READINESS BRIEF"
    subtitle.text = "Classification: UNCLASSIFIED\nDate: 15 FEB 2026\nBriefing Officer: CPT Morgan"

    # Slide 2: BLUF
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    title_box = slide.shapes.add_textbox(Inches(1), Inches(0.5), Inches(8), Inches(0.8))
    p = title_box.text_frame.paragraphs[0]
    p.text = "BOTTOM LINE UP FRONT"
    p.font.size = Pt(28)
    p.font.bold = True
    p.alignment = PP_ALIGN.CENTER

    bluf_box = slide.shapes.add_textbox(Inches(1), Inches(1.8), Inches(8), Inches(2))
    p = bluf_box.text_frame.paragraphs[0]
    p.text = "• Overall unit readiness: 92% (GREEN)\n• All critical systems operational\n• Personnel at 90% strength\n• Training objectives on track\n• No mission-critical deficiencies"
    p.font.size = Pt(20)
    p.line_spacing = 1.5

    # Slide 3: Personnel Status
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    title_box = slide.shapes.add_textbox(Inches(1), Inches(0.5), Inches(8), Inches(0.6))
    p = title_box.text_frame.paragraphs[0]
    p.text = "PERSONNEL STATUS"
    p.font.size = Pt(24)
    p.font.bold = True

    # Status indicator
    shape = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, Inches(8), Inches(0.5), Inches(1.2), Inches(0.5))
    shape.fill.solid()
    shape.fill.fore_color.rgb = RGBColor(34, 139, 34)  # GREEN
    shape.text_frame.text = "GREEN"
    shape.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
    shape.text_frame.paragraphs[0].alignment = PP_ALIGN.CENTER

    # Table
    table = slide.shapes.add_table(5, 3, Inches(1.5), Inches(1.5), Inches(7), Inches(3)).table
    table.cell(0, 0).text = "Category"
    table.cell(0, 1).text = "Current"
    table.cell(0, 2).text = "Authorized"
    table.cell(1, 0).text = "Officers"
    table.cell(1, 1).text = "45"
    table.cell(1, 2).text = "50"
    table.cell(2, 0).text = "Enlisted"
    table.cell(2, 1).text = "405"
    table.cell(2, 2).text = "450"
    table.cell(3, 0).text = "Deployed"
    table.cell(3, 1).text = "75"
    table.cell(3, 2).text = "—"
    table.cell(4, 0).text = "TOTAL"
    table.cell(4, 1).text = "450"
    table.cell(4, 2).text = "500"

    # Format header
    for col in range(3):
        cell = table.cell(0, col)
        cell.fill.solid()
        cell.fill.fore_color.rgb = RGBColor(0, 51, 102)
        cell.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
        cell.text_frame.paragraphs[0].font.bold = True

    # Slide 4: Equipment Readiness
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    title_box = slide.shapes.add_textbox(Inches(1), Inches(0.5), Inches(8), Inches(0.6))
    p = title_box.text_frame.paragraphs[0]
    p.text = "EQUIPMENT READINESS"
    p.font.size = Pt(24)
    p.font.bold = True

    # Status boxes
    systems = [
        ("Communications", "GREEN", 1.5),
        ("Vehicles", "AMBER", 3),
        ("Weapons", "GREEN", 4.5),
        ("IT Systems", "GREEN", 6),
    ]

    for system, status, top_pos in systems:
        # System name
        name_box = slide.shapes.add_textbox(Inches(2), Inches(top_pos), Inches(4), Inches(0.4))
        name_box.text_frame.text = system
        name_box.text_frame.paragraphs[0].font.size = Pt(18)

        # Status indicator
        color = RGBColor(34, 139, 34) if status == "GREEN" else RGBColor(255, 191, 0)
        shape = slide.shapes.add_shape(MSO_SHAPE.RECTANGLE, Inches(6.5), Inches(top_pos), Inches(1.2), Inches(0.4))
        shape.fill.solid()
        shape.fill.fore_color.rgb = color
        shape.text_frame.text = status
        shape.text_frame.paragraphs[0].font.color.rgb = RGBColor(255, 255, 255)
        shape.text_frame.paragraphs[0].alignment = PP_ALIGN.CENTER

    # Slide 5: Summary & Questions
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    title_box = slide.shapes.add_textbox(Inches(1), Inches(2), Inches(8), Inches(1))
    p = title_box.text_frame.paragraphs[0]
    p.text = "QUESTIONS?"
    p.font.size = Pt(44)
    p.font.bold = True
    p.alignment = PP_ALIGN.CENTER

    footer_box = slide.shapes.add_textbox(Inches(1), Inches(6.5), Inches(8), Inches(0.5))
    p = footer_box.text_frame.paragraphs[0]
    p.text = "UNCLASSIFIED"
    p.font.size = Pt(12)
    p.alignment = PP_ALIGN.CENTER

    prs.save('unit_readiness_briefing.pptx')
    return "Briefing created: unit_readiness_briefing.pptx"

# Generate the briefing
create_readiness_briefing()
```

## Usage Tips

- **Slide dimensions**: Default is 10" × 7.5" (4:3) or 13.33" × 7.5" (16:9)
- **Font sizes**: Title 28-36pt, Body 18-24pt, Tables 14-16pt
- **Margins**: Keep 0.5-1" margins on all sides
- **Military standards**: Use ALL CAPS for classifications, include dates in DD MMM YYYY format
- **Color accessibility**: Ensure sufficient contrast (3:1 minimum for large text)
- **File size**: Compress images before adding to keep PPTX < 10MB

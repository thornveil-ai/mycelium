---
id: builtin_pdf
name: PDF Processing
description: Read, merge, split, rotate, watermark, and generate PDF documents.
category: document
---
# PDF Generation Skill (reportlab / fpdf2)

## Overview
Generate professional PDF documents using Python's reportlab (advanced) or fpdf2 (simple) libraries. Suitable for reports, forms, military correspondence, and formatted documents.

## Library Imports

```python
# reportlab - Advanced PDF generation
from reportlab.lib.pagesizes import letter, A4
from reportlab.lib.units import inch
from reportlab.lib import colors
from reportlab.lib.styles import getSampleStyleSheet, ParagraphStyle
from reportlab.lib.enums import TA_LEFT, TA_CENTER, TA_RIGHT, TA_JUSTIFY
from reportlab.platypus import SimpleDocTemplate, Paragraph, Spacer, Table, TableStyle, PageBreak, Image
from reportlab.pdfgen import canvas
from datetime import datetime

# fpdf2 - Simple PDF generation
from fpdf import FPDF
```

## Basic PDF Creation

### reportlab Canvas (Low-level)
```python
from reportlab.pdfgen import canvas
from reportlab.lib.pagesizes import letter

def create_simple_pdf(filename):
    c = canvas.Canvas(filename, pagesize=letter)
    width, height = letter

    # Add text
    c.drawString(100, height - 100, "Hello World")
    c.drawString(100, height - 130, "Simple PDF Document")

    # Save
    c.save()
```

### fpdf2 (Simple approach)
```python
from fpdf import FPDF

def create_simple_fpdf(filename):
    pdf = FPDF()
    pdf.add_page()
    pdf.set_font("Arial", size=12)
    pdf.cell(200, 10, txt="Hello World", ln=True, align='C')
    pdf.output(filename)
```

## Text Formatting

### Fonts, Sizes, Colors
```python
# reportlab
from reportlab.lib.colors import HexColor

c = canvas.Canvas("text_demo.pdf")
c.setFont("Helvetica-Bold", 16)
c.setFillColor(colors.darkblue)
c.drawString(100, 700, "Bold Blue Header")

c.setFont("Times-Roman", 12)
c.setFillColor(colors.black)
c.drawString(100, 680, "Regular body text")

# fpdf2
pdf = FPDF()
pdf.add_page()
pdf.set_font("Arial", "B", 16)
pdf.set_text_color(0, 0, 139)  # RGB
pdf.cell(0, 10, "Bold Blue Header", ln=True)
pdf.set_font("Times", "", 12)
pdf.set_text_color(0, 0, 0)
pdf.cell(0, 10, "Regular body text", ln=True)
```

### Alignment
```python
# reportlab Platypus
from reportlab.platypus import Paragraph
from reportlab.lib.enums import TA_CENTER

style = ParagraphStyle(name='Centered', alignment=TA_CENTER, fontSize=14)
para = Paragraph("Centered text", style)

# fpdf2
pdf.cell(0, 10, "Centered", align='C', ln=True)
pdf.cell(0, 10, "Left aligned", align='L', ln=True)
pdf.cell(0, 10, "Right aligned", align='R', ln=True)
```

## Tables

### reportlab Tables
```python
from reportlab.platypus import Table, TableStyle
from reportlab.lib import colors

data = [
    ['Name', 'Rank', 'Unit', 'Clearance'],
    ['Smith, John', 'CPT', '1-101 IN', 'SECRET'],
    ['Doe, Jane', 'MAJ', '2-502 IN', 'TS/SCI'],
    ['Johnson, Bob', '1LT', '3-187 IN', 'SECRET']
]

table = Table(data, colWidths=[2*inch, 1*inch, 1.5*inch, 1.2*inch])
table.setStyle(TableStyle([
    ('BACKGROUND', (0, 0), (-1, 0), colors.grey),
    ('TEXTCOLOR', (0, 0), (-1, 0), colors.whitesmoke),
    ('ALIGN', (0, 0), (-1, -1), 'CENTER'),
    ('FONTNAME', (0, 0), (-1, 0), 'Helvetica-Bold'),
    ('FONTSIZE', (0, 0), (-1, 0), 12),
    ('BOTTOMPADDING', (0, 0), (-1, 0), 12),
    ('BACKGROUND', (0, 1), (-1, -1), colors.beige),
    ('GRID', (0, 0), (-1, -1), 1, colors.black)
]))
```

## Images

```python
# reportlab Canvas
from reportlab.lib.utils import ImageReader

c = canvas.Canvas("image_demo.pdf")
c.drawImage("logo.png", 50, 700, width=100, height=50, preserveAspectRatio=True)

# reportlab Platypus
from reportlab.platypus import Image
img = Image("logo.png", width=2*inch, height=1*inch)

# fpdf2
pdf.image("logo.png", x=10, y=10, w=50)
```

## Headers and Footers with Page Numbers

```python
from reportlab.platypus import SimpleDocTemplate, Paragraph, PageBreak
from reportlab.lib.pagesizes import letter

class NumberedCanvas(canvas.Canvas):
    def __init__(self, *args, **kwargs):
        canvas.Canvas.__init__(self, *args, **kwargs)
        self._saved_page_states = []

    def showPage(self):
        self._saved_page_states.append(dict(self.__dict__))
        self._startPage()

    def save(self):
        num_pages = len(self._saved_page_states)
        for state in self._saved_page_states:
            self.__dict__.update(state)
            self.draw_page_number(num_pages)
            canvas.Canvas.showPage(self)
        canvas.Canvas.save(self)

    def draw_page_number(self, page_count):
        width, height = letter
        # Header
        self.setFont("Helvetica", 9)
        self.drawString(50, height - 30, "UNCLASSIFIED")
        self.drawRightString(width - 50, height - 30, datetime.now().strftime("%Y-%m-%d"))

        # Footer
        self.drawCentredString(width / 2.0, 30,
            f"Page {self._pageNumber} of {page_count}")
        self.drawString(50, 30, "UNCLASSIFIED")

# Usage
doc = SimpleDocTemplate("numbered.pdf", pagesize=letter)
doc.build(story, canvasmaker=NumberedCanvas)
```

## Multi-page Documents with Platypus

```python
from reportlab.platypus import SimpleDocTemplate, Paragraph, Spacer, PageBreak
from reportlab.lib.styles import getSampleStyleSheet
from reportlab.lib.units import inch

def create_multipage_doc(filename):
    doc = SimpleDocTemplate(filename, pagesize=letter,
                           leftMargin=1*inch, rightMargin=1*inch,
                           topMargin=1*inch, bottomMargin=1*inch)

    story = []
    styles = getSampleStyleSheet()

    # Title
    title = Paragraph("OPERATIONAL REPORT", styles['Title'])
    story.append(title)
    story.append(Spacer(1, 0.5*inch))

    # Body paragraphs
    for i in range(5):
        para = Paragraph(f"Section {i+1}: Lorem ipsum dolor sit amet...", styles['BodyText'])
        story.append(para)
        story.append(Spacer(1, 0.2*inch))

    # Page break
    story.append(PageBreak())

    # Second page content
    story.append(Paragraph("ANNEX A - PERSONNEL", styles['Heading1']))

    doc.build(story)
```

## Custom Styles

```python
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.enums import TA_JUSTIFY

# Create custom style
custom_style = ParagraphStyle(
    name='MilitaryBody',
    parent=styles['BodyText'],
    fontName='Times-Roman',
    fontSize=12,
    leading=14,
    alignment=TA_JUSTIFY,
    spaceAfter=10,
    firstLineIndent=0.5*inch
)

# Use it
para = Paragraph("Justified military format text...", custom_style)
```

## Military Document Formatting Conventions

```python
def military_header_style():
    return ParagraphStyle(
        name='MilHeader',
        fontName='Helvetica-Bold',
        fontSize=12,
        alignment=TA_CENTER,
        spaceAfter=12,
        textTransform='uppercase'
    )

def classification_marking(text="UNCLASSIFIED"):
    return ParagraphStyle(
        name='Classification',
        fontName='Helvetica-Bold',
        fontSize=10,
        alignment=TA_CENTER,
        textColor=colors.black
    )

# Standard memo format
# - 1" margins all sides
# - 12pt Times New Roman body
# - Single-spaced
# - Classification markings top/bottom center
# - Date format: DD MONTH YYYY (e.g., 15 February 2026)
```

## Complete Example: Military Report Template

```python
from reportlab.platypus import SimpleDocTemplate, Paragraph, Spacer, Table, TableStyle, PageBreak
from reportlab.lib.pagesizes import letter
from reportlab.lib.styles import getSampleStyleSheet, ParagraphStyle
from reportlab.lib.enums import TA_CENTER, TA_JUSTIFY
from reportlab.lib.units import inch
from reportlab.lib import colors
from datetime import datetime

def create_military_report(filename, classification="UNCLASSIFIED"):
    doc = SimpleDocTemplate(filename, pagesize=letter,
                           leftMargin=1*inch, rightMargin=1*inch,
                           topMargin=1.2*inch, bottomMargin=1*inch)

    story = []
    styles = getSampleStyleSheet()

    # Custom styles
    header_style = ParagraphStyle(
        name='MilHeader',
        fontName='Helvetica-Bold',
        fontSize=14,
        alignment=TA_CENTER,
        spaceAfter=12
    )

    # Classification marking
    story.append(Paragraph(classification, header_style))
    story.append(Spacer(1, 0.3*inch))

    # Header block
    story.append(Paragraph("DEPARTMENT OF THE ARMY", header_style))
    story.append(Paragraph("1ST BATTALION, 101ST INFANTRY REGIMENT", header_style))
    story.append(Paragraph("101ST AIRBORNE DIVISION (AIR ASSAULT)", header_style))
    story.append(Spacer(1, 0.5*inch))

    # Memo header
    story.append(Paragraph(f"SUBJECT: After Action Report - Training Exercise", styles['Heading2']))
    story.append(Spacer(1, 0.2*inch))

    # Date
    date_str = datetime.now().strftime("%d %B %Y")
    story.append(Paragraph(f"Date: {date_str}", styles['Normal']))
    story.append(Spacer(1, 0.3*inch))

    # Body sections
    sections = [
        ("1. PURPOSE", "This report summarizes the training exercise conducted from 10-12 February 2026."),
        ("2. SCOPE", "The exercise involved Company A and Company B in a force-on-force scenario."),
        ("3. RESULTS", "All training objectives were met. Personnel performance was satisfactory.")
    ]

    for heading, text in sections:
        story.append(Paragraph(heading, styles['Heading3']))
        story.append(Spacer(1, 0.1*inch))
        story.append(Paragraph(text, styles['BodyText']))
        story.append(Spacer(1, 0.2*inch))

    # Table of personnel
    story.append(Paragraph("4. PERSONNEL ROSTER", styles['Heading3']))
    story.append(Spacer(1, 0.1*inch))

    data = [
        ['Name', 'Rank', 'Position', 'Performance'],
        ['Smith, John A.', 'CPT', 'Commander', 'Excellent'],
        ['Doe, Jane M.', '1LT', 'XO', 'Satisfactory'],
        ['Johnson, Robert', 'MSG', 'First Sergeant', 'Excellent']
    ]

    table = Table(data, colWidths=[2*inch, 1*inch, 1.5*inch, 1.3*inch])
    table.setStyle(TableStyle([
        ('BACKGROUND', (0, 0), (-1, 0), colors.grey),
        ('TEXTCOLOR', (0, 0), (-1, 0), colors.whitesmoke),
        ('ALIGN', (0, 0), (-1, -1), 'LEFT'),
        ('FONTNAME', (0, 0), (-1, 0), 'Helvetica-Bold'),
        ('FONTSIZE', (0, 0), (-1, -1), 10),
        ('BOTTOMPADDING', (0, 0), (-1, 0), 8),
        ('GRID', (0, 0), (-1, -1), 0.5, colors.black)
    ]))
    story.append(table)
    story.append(Spacer(1, 0.5*inch))

    # Signature block
    story.append(Spacer(1, 0.5*inch))
    story.append(Paragraph("JOHN A. SMITH", styles['Normal']))
    story.append(Paragraph("CPT, IN", styles['Normal']))
    story.append(Paragraph("Commanding", styles['Normal']))

    # Build with numbered pages
    doc.build(story, canvasmaker=NumberedCanvas)

# Generate the report
create_military_report("training_report.pdf", "UNCLASSIFIED")
```

## Best Practices

1. **Use Platypus for complex documents** - SimpleDocTemplate handles pagination automatically
2. **Define styles once** - Reuse ParagraphStyle objects for consistency
3. **Test with real data** - Ensure tables and text fit within margins
4. **Classification markings** - Always include top/bottom on classified documents
5. **Page numbers** - Use custom Canvas class for headers/footers
6. **Font availability** - Stick to standard fonts (Helvetica, Times, Courier) for portability
7. **Units** - Use `from reportlab.lib.units import inch, cm` for clarity
8. **Tables** - Calculate column widths to fit page width minus margins

## Common Use Cases

- **Memorandums**: Header block, subject line, body, signature block
- **Reports**: Multi-section with tables, charts, appendices
- **Forms**: Pre-printed fields with fillable data
- **Rosters**: Personnel tables with photos and clearance levels
- **Briefings**: Title slides, bullet points, classification markings

This skill enables automated generation of professional military and business documents in PDF format.

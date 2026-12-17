---
id: builtin_docx
name: Word Documents
description: Create, edit, and analyze Word documents (.docx) using python-docx.
category: document
---
# DOCX Generation Skill (python-docx)

## Library Setup

```python
from docx import Document
from docx.shared import Inches, Pt, RGBColor
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.enum.style import WD_STYLE_TYPE
from docx.oxml.ns import qn
from docx.oxml import OxmlElement

# Version: python-docx 0.8.11+
# Install: pip install python-docx
```

## Basic Document Creation

```python
# Create new document
doc = Document()

# Add headings (levels 1-9)
doc.add_heading('Document Title', level=0)  # Title
doc.add_heading('Section 1', level=1)
doc.add_heading('Subsection 1.1', level=2)

# Add paragraphs
p = doc.add_paragraph('This is a regular paragraph.')
doc.add_paragraph('Paragraph with style.', style='Intense Quote')

# Add runs (inline formatting)
p = doc.add_paragraph()
p.add_run('Bold text ').bold = True
p.add_run('Italic text ').italic = True
p.add_run('Bold and italic ').bold = True
p.runs[-1].italic = True

# Save document
doc.save('output.docx')
```

## Text Formatting

```python
# Font properties
run = p.add_run('Formatted text')
run.font.name = 'Times New Roman'
run.font.size = Pt(12)
run.font.bold = True
run.font.italic = False
run.font.underline = True
run.font.color.rgb = RGBColor(0, 0, 255)  # Blue

# Paragraph alignment
p.alignment = WD_ALIGN_PARAGRAPH.CENTER  # LEFT, RIGHT, CENTER, JUSTIFY

# Line spacing
from docx.shared import Pt
p.paragraph_format.line_spacing = 1.5  # 1.5x spacing
p.paragraph_format.space_before = Pt(12)
p.paragraph_format.space_after = Pt(12)

# Indentation
p.paragraph_format.left_indent = Inches(0.5)
p.paragraph_format.first_line_indent = Inches(0.25)
```

## Lists

```python
# Bulleted list
doc.add_paragraph('Item 1', style='List Bullet')
doc.add_paragraph('Item 2', style='List Bullet')

# Numbered list
doc.add_paragraph('First item', style='List Number')
doc.add_paragraph('Second item', style='List Number')
```

## Tables

```python
# Create table (rows, cols)
table = doc.add_table(rows=3, cols=3)
table.style = 'Light Grid Accent 1'

# Access cells
cell = table.rows[0].cells[0]
cell.text = 'Header 1'

# Add rows dynamically
row = table.add_row()
row.cells[0].text = 'Data'

# Cell formatting
cell.paragraphs[0].runs[0].font.bold = True

# Merge cells
cell_a = table.cell(0, 0)
cell_b = table.cell(0, 1)
cell_a.merge(cell_b)

# Border styling (advanced)
def set_cell_border(cell, **kwargs):
    tc = cell._element
    tcPr = tc.get_or_add_tcPr()
    for edge in ('top', 'left', 'bottom', 'right'):
        if edge in kwargs:
            edge_data = kwargs.get(edge)
            edge_el = OxmlElement(f'w:{edge}')
            edge_el.set(qn('w:val'), 'single')
            edge_el.set(qn('w:sz'), str(edge_data))
            edge_el.set(qn('w:color'), '000000')
            tcPr.append(edge_el)
```

## Page Layout & Sections

```python
# Set margins (all sections)
sections = doc.sections
for section in sections:
    section.top_margin = Inches(1.0)
    section.bottom_margin = Inches(1.0)
    section.left_margin = Inches(1.0)
    section.right_margin = Inches(1.0)

# Page orientation
from docx.enum.section import WD_ORIENT
section.orientation = WD_ORIENT.LANDSCAPE
section.page_width = Inches(11)
section.page_height = Inches(8.5)

# Add section break
doc.add_section()
```

## Headers and Footers

```python
# Access header/footer
section = doc.sections[0]
header = section.header
footer = section.footer

# Add content to header
header_para = header.paragraphs[0]
header_para.text = "OFFICIAL USE ONLY"
header_para.alignment = WD_ALIGN_PARAGRAPH.CENTER
header_para.runs[0].font.bold = True
header_para.runs[0].font.size = Pt(10)

# Add page numbers to footer
footer_para = footer.paragraphs[0]
footer_para.alignment = WD_ALIGN_PARAGRAPH.CENTER
footer_para.text = "Page "
# Page number field
run = footer_para.add_run()
fldChar1 = OxmlElement('w:fldChar')
fldChar1.set(qn('w:fldCharType'), 'begin')
run._r.append(fldChar1)
run = footer_para.add_run()
instrText = OxmlElement('w:instrText')
instrText.text = "PAGE"
run._r.append(instrText)
run = footer_para.add_run()
fldChar2 = OxmlElement('w:fldChar')
fldChar2.set(qn('w:fldCharType'), 'end')
run._r.append(fldChar2)
```

## Images and Logos

```python
# Add image
doc.add_picture('logo.png', width=Inches(1.5))

# Add image to specific location (e.g., header)
section = doc.sections[0]
header = section.header
header_para = header.paragraphs[0]
run = header_para.add_run()
run.add_picture('logo.png', width=Inches(1.0))
```

## Military/DoD Document Conventions

### Naval Memo Format

```python
def create_naval_memo(from_line, to_line, subj, date_str, body_paragraphs):
    doc = Document()

    # Letterhead spacing
    doc.add_paragraph()

    # FROM/TO/SUBJ block (standard Navy format)
    p = doc.add_paragraph()
    p.add_run('FROM:  ').bold = True
    p.add_run(from_line)

    p = doc.add_paragraph()
    p.add_run('TO:    ').bold = True
    p.add_run(to_line)

    p = doc.add_paragraph()
    p.add_run('SUBJ:  ').bold = True
    p.add_run(subj.upper())

    # Ref/Encl if needed
    # p = doc.add_paragraph()
    # p.add_run('REF:   ').bold = True
    # p.add_run('(a) Reference document')

    # Date line
    doc.add_paragraph()
    doc.add_paragraph(date_str)

    # Body
    doc.add_paragraph()
    for idx, para_text in enumerate(body_paragraphs, 1):
        p = doc.add_paragraph(f'{idx}.  {para_text}')

    # Signature block
    doc.add_paragraph()
    doc.add_paragraph()
    doc.add_paragraph()
    sig_para = doc.add_paragraph('SIGNATURE BLOCK')
    sig_para.alignment = WD_ALIGN_PARAGRAPH.CENTER

    return doc
```

### NAVADMIN Format

```python
def create_navadmin(msg_number, subj, body_lines):
    doc = Document()

    # All caps, no formatting
    p = doc.add_paragraph('ROUTINE')
    p = doc.add_paragraph(f'R {msg_number.replace("-", "")}Z DEC 25')
    p = doc.add_paragraph('FM CNO WASHINGTON DC')
    p = doc.add_paragraph('TO NAVADMIN')
    p = doc.add_paragraph('INFO CNO WASHINGTON DC')
    p = doc.add_paragraph('BT')
    p = doc.add_paragraph('UNCLAS')
    doc.add_paragraph()

    p = doc.add_paragraph(f'NAVADMIN {msg_number}')
    doc.add_paragraph()
    p = doc.add_paragraph('MSGID/GENADMIN/CNO WASHINGTON DC/-/DEC//')
    doc.add_paragraph()
    p = doc.add_paragraph(f'SUBJ/{subj.upper()}//')
    doc.add_paragraph()

    p = doc.add_paragraph('REF/A/DOC/OPNAVINST/-/DATE//')
    doc.add_paragraph()

    p = doc.add_paragraph('NARR/REF A IS REFERENCE DOCUMENT.//')
    doc.add_paragraph()

    p = doc.add_paragraph('RMKS/1.  ')
    for line in body_lines:
        doc.add_paragraph(line)

    doc.add_paragraph()
    p = doc.add_paragraph('2.  RELEASED BY VICE ADMIRAL AUTHORITY//')
    p = doc.add_paragraph('BT')

    return doc
```

## Complete Example: Memo Template

```python
def generate_standard_memo(data):
    doc = Document()

    # Set margins (1 inch standard)
    section = doc.sections[0]
    section.top_margin = Inches(1)
    section.bottom_margin = Inches(1)
    section.left_margin = Inches(1)
    section.right_margin = Inches(1)

    # Header with classification
    header = section.header
    h_para = header.paragraphs[0]
    h_para.text = data.get('classification', 'UNCLASSIFIED')
    h_para.alignment = WD_ALIGN_PARAGRAPH.CENTER
    h_para.runs[0].font.bold = True

    # Letterhead/Logo
    if data.get('logo_path'):
        p = doc.add_paragraph()
        p.alignment = WD_ALIGN_PARAGRAPH.CENTER
        run = p.add_run()
        run.add_picture(data['logo_path'], width=Inches(1.5))

    doc.add_paragraph()

    # FROM/TO/SUBJ
    p = doc.add_paragraph()
    run = p.add_run('FROM:  ')
    run.font.bold = True
    p.add_run(data['from'])

    p = doc.add_paragraph()
    run = p.add_run('TO:    ')
    run.font.bold = True
    p.add_run(data['to'])

    if data.get('via'):
        p = doc.add_paragraph()
        run = p.add_run('VIA:   ')
        run.font.bold = True
        p.add_run(data['via'])

    p = doc.add_paragraph()
    run = p.add_run('SUBJ:  ')
    run.font.bold = True
    p.add_run(data['subject'].upper())

    # Date
    doc.add_paragraph()
    doc.add_paragraph(data.get('date', 'DATE'))

    # Body paragraphs
    doc.add_paragraph()
    for idx, para in enumerate(data['body'], 1):
        doc.add_paragraph(f'{idx}.  {para}')

    # Signature block
    doc.add_paragraph()
    doc.add_paragraph()
    doc.add_paragraph(data.get('signature_name', 'NAME'))

    # Footer with classification
    footer = section.footer
    f_para = footer.paragraphs[0]
    f_para.text = data.get('classification', 'UNCLASSIFIED')
    f_para.alignment = WD_ALIGN_PARAGRAPH.CENTER

    return doc

# Usage
memo_data = {
    'classification': 'UNCLASSIFIED',
    'from': 'Commanding Officer, USS ENTERPRISE (CVN 65)',
    'to': 'Distribution List',
    'subject': 'Security Training Requirements',
    'date': '15 Feb 2026',
    'body': [
        'All personnel will complete annual security training by 1 March 2026.',
        'Training certificates will be forwarded to the Security Manager within 48 hours of completion.',
        'Non-compliance may result in access suspension.'
    ],
    'signature_name': 'J. DOE'
}
doc = generate_standard_memo(memo_data)
doc.save('naval_memo.docx')
```

## Complete Example: Report Template

```python
def generate_technical_report(title, author, sections_data):
    doc = Document()

    # Title page
    doc.add_heading(title, level=0)
    p = doc.add_paragraph(f'Author: {author}')
    p.alignment = WD_ALIGN_PARAGRAPH.CENTER
    p = doc.add_paragraph('Date: 15 February 2026')
    p.alignment = WD_ALIGN_PARAGRAPH.CENTER

    doc.add_page_break()

    # Table of Contents (manual)
    doc.add_heading('Table of Contents', level=1)
    for idx, section in enumerate(sections_data, 1):
        doc.add_paragraph(f'{idx}. {section["title"]}', style='List Number')

    doc.add_page_break()

    # Sections
    for idx, section in enumerate(sections_data, 1):
        doc.add_heading(f'{idx}. {section["title"]}', level=1)

        for para in section.get('paragraphs', []):
            doc.add_paragraph(para)

        # Add table if provided
        if 'table' in section:
            table_data = section['table']
            table = doc.add_table(rows=len(table_data), cols=len(table_data[0]))
            table.style = 'Light Grid Accent 1'

            for i, row_data in enumerate(table_data):
                for j, cell_data in enumerate(row_data):
                    table.rows[i].cells[j].text = str(cell_data)
                    if i == 0:  # Header row
                        table.rows[i].cells[j].paragraphs[0].runs[0].font.bold = True

    return doc
```

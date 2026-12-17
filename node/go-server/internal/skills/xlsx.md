---
id: builtin_xlsx
name: Spreadsheets
description: Create and edit Excel spreadsheets (.xlsx) with formulas and formatting.
category: document
---
# XLSX Generation Skill (openpyxl)

## Library Imports

```python
from openpyxl import Workbook, load_workbook
from openpyxl.styles import Font, PatternFill, Border, Side, Alignment, Protection
from openpyxl.utils import get_column_letter
from openpyxl.chart import BarChart, LineChart, PieChart, Reference
from openpyxl.formatting.rule import CellIsRule
from openpyxl.worksheet.datavalidation import DataValidation
```

## Basic Workbook/Sheet Creation

```python
# Create new workbook
wb = Workbook()
ws = wb.active
ws.title = "Sheet1"

# Add additional sheets
ws2 = wb.create_sheet("Sheet2")
ws3 = wb.create_sheet("Sheet3", 0)  # Insert at position 0

# Save workbook
wb.save("output.xlsx")

# Load existing workbook
wb = load_workbook("existing.xlsx")
ws = wb["Sheet1"]
```

## Writing Data

```python
# Single cell
ws["A1"] = "Header"
ws.cell(row=1, column=1, value="Header")

# Rows
ws.append(["Name", "Age", "Score"])
ws.append(["Alice", 25, 95])

# Columns (iterate)
for row in range(1, 11):
    ws.cell(row=row, column=1, value=row)

# Bulk data
data = [
    ["ID", "Name", "Department"],
    [1, "John", "Engineering"],
    [2, "Jane", "Operations"]
]
for row in data:
    ws.append(row)
```

## Formatting

```python
# Fonts
header_font = Font(name="Calibri", size=12, bold=True, color="FFFFFF")
ws["A1"].font = header_font

# Fills (backgrounds)
blue_fill = PatternFill(start_color="4472C4", end_color="4472C4", fill_type="solid")
green_fill = PatternFill(start_color="70AD47", fill_type="solid")
ws["A1"].fill = blue_fill

# Borders
thin_border = Border(
    left=Side(style="thin"),
    right=Side(style="thin"),
    top=Side(style="thin"),
    bottom=Side(style="thin")
)
ws["A1"].border = thin_border

# Number formats
ws["D2"].number_format = "#,##0.00"  # Thousands with 2 decimals
ws["E2"].number_format = "0%"        # Percentage
ws["F2"].number_format = "mm/dd/yyyy"  # Date

# Alignment
ws["A1"].alignment = Alignment(horizontal="center", vertical="center", wrap_text=True)
```

## Column Widths and Row Heights

```python
# Set column width
ws.column_dimensions["A"].width = 20
ws.column_dimensions["B"].width = 15

# Auto-size (approximate)
for column in ws.columns:
    max_length = 0
    column_letter = get_column_letter(column[0].column)
    for cell in column:
        if cell.value:
            max_length = max(max_length, len(str(cell.value)))
    ws.column_dimensions[column_letter].width = max_length + 2

# Set row height
ws.row_dimensions[1].height = 25
```

## Formulas

```python
# SUM
ws["D10"] = "=SUM(D2:D9)"

# AVERAGE
ws["E10"] = "=AVERAGE(E2:E9)"

# IF
ws["F2"] = "=IF(E2>=90, 'Pass', 'Fail')"

# VLOOKUP
ws["G2"] = "=VLOOKUP(A2, Sheet2!A:B, 2, FALSE)"

# Relative references are adjusted when copying
for row in range(3, 10):
    ws[f"F{row}"] = f"=IF(E{row}>=90, 'Pass', 'Fail')"
```

## Conditional Formatting

```python
# Highlight cells > 90
red_fill = PatternFill(start_color="FFC7CE", fill_type="solid")
red_font = Font(color="9C0006")
rule = CellIsRule(operator="greaterThan", formula=["90"], fill=red_fill, font=red_font)
ws.conditional_formatting.add("E2:E100", rule)

# Between range
yellow_fill = PatternFill(start_color="FFEB9C", fill_type="solid")
rule2 = CellIsRule(operator="between", formula=["70", "89"], fill=yellow_fill)
ws.conditional_formatting.add("E2:E100", rule2)
```

## Charts

```python
# Bar Chart
chart = BarChart()
chart.title = "Scores by Person"
chart.x_axis.title = "Name"
chart.y_axis.title = "Score"
data = Reference(ws, min_col=3, min_row=1, max_row=10)
categories = Reference(ws, min_col=2, min_row=2, max_row=10)
chart.add_data(data, titles_from_data=True)
chart.set_categories(categories)
ws.add_chart(chart, "F2")

# Line Chart
line_chart = LineChart()
line_chart.title = "Trend Over Time"
line_chart.add_data(Reference(ws, min_col=3, min_row=1, max_row=10), titles_from_data=True)
ws.add_chart(line_chart, "F15")

# Pie Chart
pie = PieChart()
pie.title = "Distribution"
data = Reference(ws, min_col=3, min_row=2, max_row=6)
labels = Reference(ws, min_col=2, min_row=2, max_row=6)
pie.add_data(data)
pie.set_categories(labels)
ws.add_chart(pie, "F28")
```

## Data Validation

```python
# Dropdown list
dv = DataValidation(type="list", formula1='"Red,Green,Blue"', allow_blank=True)
ws.add_data_validation(dv)
dv.add("G2:G100")

# Number range
dv2 = DataValidation(type="whole", operator="between", formula1=0, formula2=100)
dv2.error = "Value must be between 0 and 100"
dv2.errorTitle = "Invalid Entry"
ws.add_data_validation(dv2)
dv2.add("H2:H100")
```

## Freeze Panes and Print Settings

```python
# Freeze top row and first column
ws.freeze_panes = "B2"

# Print settings
ws.print_options.horizontalCentered = True
ws.print_options.verticalCentered = True
ws.page_setup.orientation = "landscape"
ws.page_setup.paperSize = 1  # Letter
ws.page_setup.fitToWidth = 1
ws.page_setup.fitToHeight = 0
```

## Color Conventions

- **Blue** (`4472C4`): Input cells (user enters data)
- **Black** (default): Formula cells (calculated values)
- **Green** (`70AD47`): Internal links/references to other sheets

## Complete Example: Personnel Readiness Tracker

```python
from openpyxl import Workbook
from openpyxl.styles import Font, PatternFill, Border, Side, Alignment
from openpyxl.utils import get_column_letter
from openpyxl.formatting.rule import CellIsRule
from openpyxl.chart import BarChart, Reference

# Create workbook
wb = Workbook()
ws = wb.active
ws.title = "Readiness Tracker"

# Headers
headers = ["ID", "Name", "Unit", "Training Score", "Medical", "Equipment", "Overall %", "Status"]
ws.append(headers)

# Format headers
header_font = Font(bold=True, color="FFFFFF", size=11)
header_fill = PatternFill(start_color="2E75B6", fill_type="solid")
header_alignment = Alignment(horizontal="center", vertical="center")

for col in range(1, len(headers) + 1):
    cell = ws.cell(row=1, column=col)
    cell.font = header_font
    cell.fill = header_fill
    cell.alignment = header_alignment

# Sample data
personnel = [
    [1, "SSG Adams", "Alpha", 95, "Green", "Complete"],
    [2, "SFC Baker", "Bravo", 78, "Yellow", "Partial"],
    [3, "CPT Chen", "Charlie", 92, "Green", "Complete"],
    [4, "SGT Davis", "Alpha", 65, "Red", "Incomplete"],
    [5, "LT Evans", "Bravo", 88, "Green", "Complete"]
]

blue_fill = PatternFill(start_color="D6E4F5", fill_type="solid")
green_fill = PatternFill(start_color="E2EFDA", fill_type="solid")

for idx, person in enumerate(personnel, start=2):
    ws.append(person)

    # Blue fill for input columns (Training Score, Medical, Equipment)
    for col in [4, 5, 6]:
        ws.cell(row=idx, column=col).fill = blue_fill

    # Overall % formula (average of training score normalized)
    ws[f"G{idx}"] = f"=D{idx}/100"
    ws[f"G{idx}"].number_format = "0%"

    # Status formula
    ws[f"H{idx}"] = f'=IF(G{idx}>=0.9,"Ready",IF(G{idx}>=0.7,"Marginal","Not Ready"))'
    ws[f"H{idx}"].fill = green_fill

# Column widths
widths = [5, 15, 12, 15, 12, 15, 12, 12]
for idx, width in enumerate(widths, start=1):
    ws.column_dimensions[get_column_letter(idx)].width = width

# Borders
thin = Side(style="thin", color="000000")
border = Border(left=thin, right=thin, top=thin, bottom=thin)
for row in ws[f"A1:H{len(personnel)+1}"]:
    for cell in row:
        cell.border = border

# Conditional formatting for Status
red_fill = PatternFill(start_color="FFC7CE", fill_type="solid")
yellow_fill = PatternFill(start_color="FFEB9C", fill_type="solid")
green_status_fill = PatternFill(start_color="C6EFCE", fill_type="solid")

rule1 = CellIsRule(operator="equal", formula=['"Not Ready"'], fill=red_fill)
rule2 = CellIsRule(operator="equal", formula=['"Marginal"'], fill=yellow_fill)
rule3 = CellIsRule(operator="equal", formula=['"Ready"'], fill=green_status_fill)

ws.conditional_formatting.add("H2:H100", rule1)
ws.conditional_formatting.add("H2:H100", rule2)
ws.conditional_formatting.add("H2:H100", rule3)

# Summary section
ws["A8"] = "SUMMARY"
ws["A8"].font = Font(bold=True, size=12)
ws["A9"] = "Total Personnel:"
ws["B9"] = f"=COUNTA(B2:B{len(personnel)+1})"
ws["A10"] = "Ready:"
ws["B10"] = f'=COUNTIF(H2:H{len(personnel)+1},"Ready")'
ws["A11"] = "Marginal:"
ws["B11"] = f'=COUNTIF(H2:H{len(personnel)+1},"Marginal")'
ws["A12"] = "Not Ready:"
ws["B12"] = f'=COUNTIF(H2:H{len(personnel)+1},"Not Ready")'

# Chart
chart = BarChart()
chart.title = "Readiness Distribution"
chart.x_axis.title = "Category"
chart.y_axis.title = "Count"
data = Reference(ws, min_col=2, min_row=10, max_row=12)
categories = Reference(ws, min_col=1, min_row=10, max_row=12)
chart.add_data(data)
chart.set_categories(categories)
ws.add_chart(chart, "D8")

# Freeze panes
ws.freeze_panes = "A2"

# Save
wb.save("personnel_readiness.xlsx")
print("Personnel Readiness Tracker created successfully!")
```

## Best Practices

1. Always use consistent color coding (blue/black/green convention)
2. Protect formula cells to prevent accidental editing
3. Use data validation to enforce input constraints
4. Include clear headers and freeze panes for navigation
5. Add conditional formatting for visual status indicators
6. Document formulas with comments or a separate instructions sheet
7. Set appropriate column widths and row heights for readability
8. Use named ranges for complex formulas (e.g., `wb.define_name('InputData', 'A2:F100')`)

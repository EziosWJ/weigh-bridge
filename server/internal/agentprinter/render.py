"""Render a compact sheet with solid table rules for the SK-820 (180 dpi).
Runtime dependencies: python3, Pillow, and an installed Chinese TrueType font.
"""
import json
import math
import os
import sys
from PIL import Image, ImageDraw, ImageFont

DEFAULT_WIDTH, HEIGHT = 1240, 600


def resolve_font():
    configured = os.environ.get('WEIGHBRIDGE_PRINT_FONT', '').strip()
    if configured:
        return configured
    candidates = (
        '/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc',
        '/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc',
        os.path.expanduser('~/.fonts/NotoSansCJK-Regular.ttc'),
        os.path.expanduser('~/.fonts/NotoSansSC-Regular.ttf'),
        os.path.expanduser('~/.local/share/fonts/NotoSansSC-Regular.ttf'),
    )
    for path in candidates:
        if os.path.exists(path):
            return path
    return candidates[0]


FONT = resolve_font()


def rounded(value):
    # Match Go math.Round: half away from zero, including negative offsets.
    return math.floor(value + 0.5) if value >= 0 else math.ceil(value - 0.5)


def geometry(sheet, centered=True):
    c = sheet.get('calibration') or {}
    width_mm = c.get('printWidthMm', 175)
    scale = c.get('printScale') or 1
    form_length = c.get('formLengthMm', 93 if sheet.get('template') in ('weighing-compact-v2', 'weighing-compact-v3') else 99)
    x, y = c.get('offsetXmm', 0), c.get('offsetYmm', 0)
    if not all(math.isfinite(v) for v in (width_mm, scale, form_length, x, y)):
        raise ValueError('calibration must be finite')
    if (not 100 <= width_mm <= 210 or not .5 <= scale <= 1.5
            or not 85 <= form_length <= 300 or not 0 <= x <= 30 or not -30 <= y <= 30):
        raise ValueError('calibration outside allowed range')
    width = rounded(width_mm * 180 / 25.4)
    base_height = 576 if sheet.get('template') in ('weighing-compact-v2', 'weighing-compact-v3') else HEIGHT
    scaled_width, scaled_height = rounded(width * scale), rounded(base_height * scale)
    dx, dy = rounded(x * 180 / 25.4), rounded(y * 180 / 25.4)
    if centered and sheet.get('template') in ('weighing-compact-v2', 'weighing-compact-v3'):
        # The tractor strips sit outside the centered 210 mm print window.
        # Calibrated offsets translate from that centered position.
        dx += max(0, (rounded(210 * 180 / 25.4) - scaled_width) // 2)
        dy += max(0, (rounded(form_length * 180 / 25.4) - scaled_height) // 2)
    if dy < 0:
        raise ValueError('vertical offset exceeds centered top margin')
    feed_height = ((scaled_height + dy + 23) // 24) * 24
    form_units = rounded(form_length * 360 / 25.4)
    if scaled_width + dx > rounded(210 * 180 / 25.4) or feed_height * 2 > form_units:
        raise ValueError('calibration offsets exceed printable area')
    return width, scaled_width, scaled_height, dx, dy, form_units


def calibration_pattern(im, font_path):
    # Rulers are added AFTER scaling: each tick always represents a physical mm.
    draw = ImageDraw.Draw(im)
    w, h = im.size
    draw.rectangle((0, 0, w - 1, h - 1), outline=0)
    for x in (w // 2,):
        draw.line((x, 0, x, 2), fill=0)
        draw.line((x, h - 3, x, h - 1), fill=0)
    for y in (h // 2,):
        draw.line((0, y, 2, y), fill=0)
        draw.line((w - 3, y, w - 1, y), fill=0)
    font = ImageFont.truetype(font_path, 12)
    origin, baseline = 18, h - 2
    draw.line((origin, baseline, w - 18, baseline), fill=0)
    for mm in range(int((w - 36) * 25.4 / 180) + 1):
        x = origin + rounded(mm * 180 / 25.4)
        length = 7 if mm % 10 == 0 else 3
        draw.line((x, baseline - length, x, baseline), fill=0)
        if mm % 10 == 0:
            draw.text((x, baseline - 9), str(mm), font=font, fill=0, anchor='mb')


def wrap_text(draw, text, font, max_width):
    """Wrap every character without ever dropping content."""
    lines = []
    for paragraph in str(text).split('\n'):
        if paragraph == '':
            lines.append('')
            continue
        line = ''
        for char in paragraph:
            if line and draw.textlength(line + char, font=font) > max_width:
                lines.append(line)
                line = char
            else:
                line += char
        lines.append(line)
    return lines or ['']


def render_notice(sheet):
    """Render a full-width notification card with dynamic height.

    Long reasons (up to 2000 characters) wrap onto as many lines as needed;
    nothing is clipped or ellipsized.
    """
    width = 1240
    padding = 56
    content_width = width - padding * 2
    font_path = FONT
    title_font = ImageFont.truetype(font_path, 50)
    marks_font = ImageFont.truetype(font_path, 26)
    label_font = ImageFont.truetype(font_path, 28)
    value_font = ImageFont.truetype(font_path, 32)
    label_width = 216
    gap = 24
    value_width = content_width - label_width - gap
    if value_width < 300:
        raise ValueError('notice width too narrow')

    measure = ImageDraw.Draw(Image.new('RGB', (1, 1), (255, 255, 255)))
    title_lines = wrap_text(measure, sheet.get('title') or '', title_font, content_width)
    marks_text = '  '.join(sheet.get('marks') or [])
    marks_lines = wrap_text(measure, marks_text, marks_font, content_width) if marks_text else []
    rows = sheet.get('rows') or []
    if not 1 <= len(rows) <= 20:
        raise ValueError('unsupported notice row count')

    prepared = []
    title_line_height = 68
    marks_line_height = 40
    value_line_height = 48
    row_gap = 26
    top = 52
    y = top
    y += len(title_lines) * title_line_height
    if marks_lines:
        y += 10 + len(marks_lines) * marks_line_height
    y += 30
    header_rule_y = y
    y += 34
    for row in rows:
        if len(row) != 1:
            raise ValueError('notice rows must be single fields')
        field = row[0]
        label = str(field.get('label') or '')
        value = str(field.get('value') or '—')
        if len(label) > 100 or len(value) > 2000:
            raise ValueError('notice field too long')
        label_lines = wrap_text(measure, label, label_font, label_width)
        value_lines = wrap_text(measure, value, value_font, value_width)
        height = max(len(label_lines) * 42, len(value_lines) * value_line_height)
        prepared.append((label_lines, value_lines, height, y))
        y += height + row_gap
    height = y - row_gap + 52
    if height > 10000:
        raise ValueError('notice exceeds maximum image height')

    accent = (180, 35, 24)
    ink = (27, 27, 27)
    muted = (102, 112, 133)
    rule = (226, 232, 240)
    im = Image.new('RGB', (width, height), (255, 255, 255))
    draw = ImageDraw.Draw(im)
    draw.rectangle((0, 0, width, 14), fill=accent)
    draw.rectangle((1, 1, width - 2, height - 2), outline=rule, width=2)

    line_y = top
    for line in title_lines:
        draw.text((padding, line_y), line, font=title_font, fill=ink)
        line_y += title_line_height
    if marks_lines:
        line_y += 10
        for line in marks_lines:
            draw.text((padding, line_y), line, font=marks_font, fill=accent)
            line_y += marks_line_height
    draw.line((padding, header_rule_y, width - padding, header_rule_y), fill=rule, width=2)
    for index, (label_lines, value_lines, row_height, row_y) in enumerate(prepared):
        label_y = row_y
        for line in label_lines:
            draw.text((padding, label_y), line, font=label_font, fill=muted)
            label_y += 42
        value_y = row_y
        for line in value_lines:
            draw.text((padding + label_width + gap, value_y), line, font=value_font, fill=ink)
            value_y += value_line_height
        if index != len(prepared) - 1:
            draw.line((padding, row_y + row_height + row_gap // 2,
                       width - padding, row_y + row_height + row_gap // 2), fill=rule, width=1)
    return im



def render_chat_card(sheet):
    """Render a standalone chat card (weight readings, test cards).

    The card has a title, optional marks and a dynamic grid of 1-3 fields per
    row. Values wrap instead of being clipped; a single-field row whose label
    starts with "本次读数" is highlighted as the main reading.
    """
    width = 1240
    padding = 56
    content_width = width - padding * 2
    font_path = FONT
    title_font = ImageFont.truetype(font_path, 52)
    marks_font = ImageFont.truetype(font_path, 26)
    label_font = ImageFont.truetype(font_path, 26)
    value_font = ImageFont.truetype(font_path, 34)
    reading_font = ImageFont.truetype(font_path, 92)
    rows = sheet.get('rows') or []
    if not 1 <= len(rows) <= 20:
        raise ValueError('unsupported chat card row count')

    measure = ImageDraw.Draw(Image.new('RGB', (1, 1), (255, 255, 255)))
    title_lines = wrap_text(measure, sheet.get('title') or '', title_font, content_width)
    marks_text = '  '.join(sheet.get('marks') or [])
    marks_lines = wrap_text(measure, marks_text, marks_font, content_width) if marks_text else []

    prepared = []
    title_line_height = 70
    marks_line_height = 40
    label_line_height = 36
    value_line_height = 46
    row_gap = 28
    top = 52
    y = top
    y += len(title_lines) * title_line_height
    if marks_lines:
        y += 8 + len(marks_lines) * marks_line_height
    y += 26
    header_rule_y = y
    y += 30
    column_gap = 28
    for row in rows:
        if not 1 <= len(row) <= 3:
            raise ValueError('unsupported cell count')
        cells = []
        for field in row:
            label = str(field.get('label') or '')
            value = str(field.get('value') or '—')
            note = str(field.get('note') or '')
            if len(label) > 100 or len(value) > 1000 or len(note) > 500:
                raise ValueError('chat card field too long')
            large = len(row) == 1 and label.startswith('本次读数')
            cell_value_font = reading_font if large else value_font
            cell_label_font = ImageFont.truetype(font_path, 30 if large else 26)
            cell_width = (content_width - column_gap * (len(row) - 1)) // len(row)
            label_lines = wrap_text(measure, label, cell_label_font, cell_width) if label else []
            value_lines = wrap_text(measure, value, cell_value_font, cell_width)
            note_lines = wrap_text(measure, note, label_font, cell_width) if note else []
            label_height = 44 if large else label_line_height
            value_height = 108 if large else value_line_height
            height = len(label_lines) * label_height + 6 + len(value_lines) * value_height
            if note_lines:
                height += 8 + len(note_lines) * label_line_height
            cells.append((label_lines, value_lines, note_lines, large, cell_label_font, cell_value_font, height))
        row_height = max(cell[6] for cell in cells)
        prepared.append((cells, row_height, y))
        y += row_height + row_gap
    height = y - row_gap + 52
    if height > 10000:
        raise ValueError('chat card exceeds maximum image height')

    accent = (180, 35, 24)
    ink = (27, 27, 27)
    muted = (102, 112, 133)
    rule = (226, 232, 240)
    im = Image.new('RGB', (width, height), (255, 255, 255))
    draw = ImageDraw.Draw(im)
    draw.rectangle((0, 0, width, 14), fill=accent)
    draw.rectangle((1, 1, width - 2, height - 2), outline=rule, width=2)

    line_y = top
    for line in title_lines:
        draw.text((padding, line_y), line, font=title_font, fill=ink)
        line_y += title_line_height
    if marks_lines:
        line_y += 8
        for line in marks_lines:
            draw.text((padding, line_y), line, font=marks_font, fill=accent)
            line_y += marks_line_height
    draw.line((padding, header_rule_y, width - padding, header_rule_y), fill=rule, width=2)
    for index, (cells, row_height, row_y) in enumerate(prepared):
        column_width = (content_width - column_gap * (len(cells) - 1)) // len(cells)
        for column, (label_lines, value_lines, note_lines, large, cell_label_font, cell_value_font, _) in enumerate(cells):
            x = padding + column * (column_width + column_gap)
            if column:
                draw.line((x - column_gap // 2, row_y, x - column_gap // 2, row_y + row_height), fill=rule, width=2)
            cell_y = row_y
            label_height = 44 if large else label_line_height
            value_height = 108 if large else value_line_height
            for line in label_lines:
                draw.text((x, cell_y), line, font=cell_label_font, fill=muted)
                cell_y += label_height
            if label_lines:
                cell_y += 6
            for line in value_lines:
                draw.text((x, cell_y), line, font=cell_value_font, fill=ink)
                cell_y += value_height
            if note_lines:
                cell_y += 8
                for line in note_lines:
                    draw.text((x, cell_y), line, font=label_font, fill=muted)
                    cell_y += label_line_height
        if index != len(prepared) - 1:
            draw.line((padding, row_y + row_height + row_gap // 2,
                       width - padding, row_y + row_height + row_gap // 2), fill=rule, width=1)
    return im



def render_weight_card(sheet):
    """Render the first/second weighing completion card for WeCom chat.

    The card follows the two independent business dimensions:
    - direction: 入厂卸货 / 出厂装货 (partner label follows direction)
    - stage: 首磅完成 / 回磅完成 (first: single primary weight; return: net
      weight primary + the original horizontal gross/tare[/deduction]/net strip)
    Primary weight label is supplied by the business snapshot, so inbound
    first weigh uses 毛重 while outbound first weigh uses 皮重.
    """
    width = 1240
    outer = 36
    card_x = outer
    card_y = outer
    card_w = width - outer * 2
    card_radius = 36
    body_pad = 46
    content_x = card_x + body_pad
    content_w = card_w - body_pad * 2
    gap = 20

    stage_code = str(sheet.get('stageCode') or 'first')
    if stage_code == 'second':
        accent = (8, 127, 152)
        accent_tint = (234, 248, 248)
        accent_border = (190, 231, 236)
        header_soft = (214, 242, 246)
    else:
        accent = (185, 54, 37)
        accent_tint = (255, 240, 235)
        accent_border = (247, 214, 205)
        header_soft = (255, 226, 220)
    outer_bg = (246, 244, 241)
    card_bg = (255, 255, 255)
    panel_bg = (250, 248, 245)
    panel_border = (240, 236, 230)
    ink = (32, 41, 56)
    muted = (111, 119, 131)
    rule = (231, 229, 226)
    shadow = (232, 228, 222)

    font_path = FONT
    stage_font = ImageFont.truetype(font_path, 62)
    direction_font = ImageFont.truetype(font_path, 34)
    field_label_font = ImageFont.truetype(font_path, 27)
    plate_font = ImageFont.truetype(font_path, 50)
    material_font = ImageFont.truetype(font_path, 44)
    partner_font = ImageFont.truetype(font_path, 40)
    doc_font = ImageFont.truetype(font_path, 36)
    hero_label_font = ImageFont.truetype(font_path, 38)
    unit_font = ImageFont.truetype(font_path, 52)
    breakdown_label_font = ImageFont.truetype(font_path, 27)
    breakdown_font = ImageFont.truetype(font_path, 42)
    breakdown_unit_font = ImageFont.truetype(font_path, 24)
    breakdown_detail_font = ImageFont.truetype(font_path, 24)
    footer_font = ImageFont.truetype(font_path, 27)

    def value_or_dash(raw):
        text = str(raw or '').strip()
        return text if text else '—'

    stage = value_or_dash(sheet.get('stage'))
    headline = stage if stage.endswith('完成') else stage + '完成'
    business = value_or_dash(sheet.get('business'))
    source_label = value_or_dash(sheet.get('sourceLabel'))
    plate = value_or_dash(sheet.get('plate'))
    material = value_or_dash(sheet.get('material'))
    party_label = value_or_dash(sheet.get('partyLabel'))
    party_name = value_or_dash(sheet.get('partyName'))
    doc_label = value_or_dash(sheet.get('docLabel'))
    doc_no = value_or_dash(sheet.get('docNo'))
    weight_label = value_or_dash(sheet.get('weightLabel'))
    reading = value_or_dash(sheet.get('reading'))
    gross = value_or_dash(sheet.get('gross'))
    tare = value_or_dash(sheet.get('tare'))
    adjustment = str(sheet.get('adjustment') or '').strip()
    adjustment_label = str(sheet.get('adjustmentLabel') or '').strip()
    adjustment_detail = str(sheet.get('adjustmentDetail') or '').strip()
    has_adjustment = adjustment not in ('', '—')
    if has_adjustment and not adjustment_label:
        adjustment_label = '扣减'
    net = value_or_dash(sheet.get('net'))
    captured_at = value_or_dash(sheet.get('capturedAt'))

    measure = ImageDraw.Draw(Image.new('RGB', (1, 1), (255, 255, 255)))

    # Header geometry: completion stage on the left, business direction on the right.
    icon_radius = 31
    icon_cx = card_x + body_pad + icon_radius
    title_x = icon_cx + icon_radius + 24
    direction_pill_h = 60
    direction_pill_w = int(measure.textlength(business, font=direction_font)) + 52
    direction_pill_x = content_x + content_w - direction_pill_w
    available_title_w = max(220, direction_pill_x - 28 - title_x)
    headline_lines = wrap_text(measure, headline, stage_font, available_title_w)
    title_line_height = 78
    header_h = max(172, len(headline_lines) * title_line_height + 64)
    header_center_y = card_y + header_h // 2
    icon_cy = header_center_y
    direction_pill_y = header_center_y - direction_pill_h // 2

    # Info panels (two columns).
    col_w = (content_w - gap) // 2
    panel_pad_x = 26
    panel_pad_y = 22
    field_label_h = 34
    value_gap = 6

    plate_lines = wrap_text(measure, plate, plate_font, col_w - panel_pad_x * 2)
    plate_line_h = 64
    material_lines = wrap_text(measure, material, material_font, col_w - panel_pad_x * 2)
    material_line_h = 54
    row_a_h = max(
        panel_pad_y + field_label_h + value_gap + len(plate_lines) * plate_line_h + panel_pad_y,
        panel_pad_y + field_label_h + value_gap + len(material_lines) * material_line_h + panel_pad_y,
    )

    partner_lines = wrap_text(measure, party_name, partner_font, col_w - panel_pad_x * 2)
    partner_line_h = 52
    doc_lines = wrap_text(measure, doc_no, doc_font, col_w - panel_pad_x * 2)
    doc_line_h = 46
    row_b_h = max(
        panel_pad_y + field_label_h + value_gap + len(partner_lines) * partner_line_h + panel_pad_y,
        panel_pad_y + field_label_h + value_gap + len(doc_lines) * doc_line_h + panel_pad_y,
    )

    row_a_y = card_y + header_h + 30
    row_b_y = row_a_y + row_a_h + gap
    hero_y = row_b_y + row_b_h + 26

    # Hero weight panel (single primary weight; no empty breakdown on first).
    hero_pad_x = 40
    hero_pad_y = 30
    hero_pill_font = hero_label_font
    hero_pill_w = int(measure.textlength(weight_label, font=hero_pill_font)) + 64
    hero_pill_h = 82
    divider_gap = 34
    divider_w = 3
    unit_text = '吨'
    unit_w = measure.textlength(unit_text, font=unit_font)
    unit_gap = 18
    available_value_w = content_w - 2 * hero_pad_x - hero_pill_w - divider_gap * 2 - divider_w - unit_w - unit_gap
    value_size = 148
    value_font = ImageFont.truetype(font_path, value_size)
    while value_size > 68 and measure.textlength(reading, font=value_font) > available_value_w:
        value_size -= 4
        value_font = ImageFont.truetype(font_path, value_size)
    reading_w = measure.textlength(reading, font=value_font)
    hero_inner_h = max(hero_pill_h, value_size + 14)
    hero_h = hero_pad_y * 2 + hero_inner_h
    group_w = hero_pill_w + divider_gap + divider_w + divider_gap + reading_w + unit_gap + unit_w
    group_x = int((width - group_w) / 2)
    hero_center_y = hero_y + hero_h // 2

    breakdown_y = hero_y + hero_h
    breakdown_h = 0
    breakdown_detail_lines = []
    if stage_code == 'second':
        breakdown_y += 22
        detail_text = ('明细：' + adjustment_detail) if has_adjustment and adjustment_detail not in ('', '—') else ''
        if detail_text:
            breakdown_detail_lines = wrap_text(measure, detail_text, breakdown_detail_font,
                                               content_w - 56)
        # Keep the original compact horizontal weight strip; deduction adds a
        # column and its detail line only when present.
        breakdown_h = 126 + (8 + len(breakdown_detail_lines) * 32 + 10 if breakdown_detail_lines else 0)
        last_body_y = breakdown_y + breakdown_h
    else:
        last_body_y = hero_y + hero_h

    # Footer: capture time only (operator intentionally omitted).
    footer_font_copy = footer_font
    footer_lines = []
    if captured_at not in ('', '—'):
        footer_text = '采集时间  ' + captured_at
        if source_label not in ('—', '', '系统采集数据'):
            footer_text += '  ·  ' + source_label
        footer_lines = wrap_text(measure, footer_text, footer_font_copy, content_w - 80)
    if footer_lines:
        footer_rule_y = last_body_y + 24
        meta_y = footer_rule_y + 22
        meta_line_h = 38
        meta_h = len(footer_lines) * meta_line_h
        content_bottom = meta_y + meta_h
    else:
        footer_rule_y = None
        meta_y = 0
        meta_line_h = 38
        content_bottom = last_body_y
    card_h = content_bottom + 36 - card_y
    height = card_y + card_h + outer
    if height > 10000:
        raise ValueError('weight card exceeds maximum image height')

    im = Image.new('RGB', (width, height), outer_bg)
    draw = ImageDraw.Draw(im)
    # Soft card shadow and white card surface.
    draw.rounded_rectangle((card_x, card_y + 8, card_x + card_w, card_y + card_h + 8),
                           radius=card_radius, fill=shadow)
    draw.rounded_rectangle((card_x, card_y, card_x + card_w, card_y + card_h),
                           radius=card_radius, fill=card_bg)
    # Colored header with rounded top corners and square bottom edge.
    draw.rounded_rectangle((card_x, card_y, card_x + card_w, card_y + header_h),
                           radius=card_radius, fill=accent)
    draw.rectangle((card_x, card_y + header_h - card_radius, card_x + card_w, card_y + header_h), fill=accent)

    # Completion check icon.
    draw.ellipse((icon_cx - icon_radius, icon_cy - icon_radius, icon_cx + icon_radius, icon_cy + icon_radius), fill=card_bg)
    draw.line((icon_cx - 12, icon_cy + 1, icon_cx - 3, icon_cy + 10, icon_cx + 14, icon_cy - 10),
              fill=accent, width=7, joint='curve')
    # Stage title on the left, business direction pill on the right.
    for index, line in enumerate(headline_lines):
        offset = int((index - (len(headline_lines) - 1) / 2) * title_line_height)
        draw.text((title_x, header_center_y + offset), line, font=stage_font, fill=card_bg,
                  anchor='lm', stroke_width=1)
    draw.rounded_rectangle((direction_pill_x, direction_pill_y,
                            direction_pill_x + direction_pill_w, direction_pill_y + direction_pill_h),
                           radius=direction_pill_h // 2, fill=card_bg)
    draw.text((direction_pill_x + direction_pill_w // 2, header_center_y),
              business, font=direction_font, fill=accent, anchor='mm')

    def draw_info_panel(x, y, w, h, label, lines, font, line_h, color=ink, stroke=0):
        draw.rounded_rectangle((x, y, x + w, y + h), radius=22, fill=panel_bg, outline=panel_border, width=2)
        cx = x + w // 2
        draw.text((cx, y + panel_pad_y), label, font=field_label_font, fill=muted, anchor='mt')
        ly = y + panel_pad_y + field_label_h + value_gap
        for line in lines:
            draw.text((cx, ly), line, font=font, fill=color, anchor='mt', stroke_width=stroke)
            ly += line_h

    draw_info_panel(content_x, row_a_y, col_w, row_a_h, '车牌号码', plate_lines, plate_font, plate_line_h, stroke=1)
    draw_info_panel(content_x + col_w + gap, row_a_y, col_w, row_a_h, '物料名称', material_lines, material_font, material_line_h)
    draw_info_panel(content_x, row_b_y, col_w, row_b_h, party_label, partner_lines, partner_font, partner_line_h)
    draw_info_panel(content_x + col_w + gap, row_b_y, col_w, row_b_h, doc_label, doc_lines, doc_font, doc_line_h)

    # Hero weight panel: label pill + thin divider + dominant primary value.
    draw.rounded_rectangle((content_x, hero_y, content_x + content_w, hero_y + hero_h),
                           radius=28, fill=accent_tint, outline=accent_border, width=2)
    pill_x = group_x
    pill_y = hero_center_y - hero_pill_h // 2
    draw.rounded_rectangle((pill_x, pill_y, pill_x + hero_pill_w, pill_y + hero_pill_h),
                           radius=28, fill=accent)
    draw.text((pill_x + hero_pill_w // 2, hero_center_y), weight_label,
              font=hero_pill_font, fill=card_bg, anchor='mm')
    divider_x = pill_x + hero_pill_w + divider_gap
    draw.line((divider_x, hero_center_y - 56, divider_x, hero_center_y + 56), fill=accent, width=divider_w)
    value_x = divider_x + divider_w + divider_gap
    baseline_y = hero_center_y + int(value_size * 0.34)
    draw.text((value_x, baseline_y), reading, font=value_font, fill=accent, anchor='ls', stroke_width=1)
    draw.text((value_x + reading_w + unit_gap, baseline_y), unit_text,
              font=unit_font, fill=accent, anchor='ls')

    # Return-only weight strip: restore the original horizontal layout. When
    # a deduction exists it becomes one extra column (no arithmetic symbols);
    # its category detail, when present, sits in a compact note line below.
    if stage_code == 'second':
        draw.rounded_rectangle((content_x, breakdown_y, content_x + content_w, breakdown_y + breakdown_h),
                               radius=22, fill=panel_bg, outline=panel_border, width=2)
        items = [('毛重', gross), ('皮重', tare)]
        if has_adjustment:
            items.append((adjustment_label, adjustment))
        items.append(('净重', net))
        col_w = content_w // len(items)
        for index, (label, value) in enumerate(items):
            col_x = content_x + index * col_w
            if index:
                draw.line((col_x, breakdown_y + 24, col_x, breakdown_y + 112), fill=rule, width=2)
            cx = col_x + col_w // 2
            draw.text((cx, breakdown_y + 20), label, font=breakdown_label_font, fill=muted, anchor='mt')
            val_w = measure.textlength(value, font=breakdown_font)
            unit_w = measure.textlength('吨', font=breakdown_unit_font)
            total_w = val_w + 10 + unit_w
            start_x = int(cx - total_w / 2)
            base_y = breakdown_y + 104
            draw.text((start_x, base_y), value, font=breakdown_font, fill=ink, anchor='ls', stroke_width=1)
            draw.text((start_x + val_w + 10, base_y), '吨', font=breakdown_unit_font, fill=muted, anchor='ls')
        if breakdown_detail_lines:
            note_rule_y = breakdown_y + 120
            draw.line((content_x + 26, note_rule_y, content_x + content_w - 26, note_rule_y), fill=rule, width=2)
            note_center_y = breakdown_y + 140
            for line in breakdown_detail_lines:
                draw.text((content_x + 30, note_center_y), line, font=breakdown_detail_font,
                          fill=muted, anchor='lm')
                note_center_y += 32

    # Footer with small clock icon and capture time, centered.
    if footer_lines:
        draw.line((content_x, footer_rule_y, content_x + content_w, footer_rule_y), fill=rule, width=2)
        line_y = meta_y
        for index, line in enumerate(footer_lines):
            line_w = measure.textlength(line, font=footer_font)
            if index == 0:
                icon_radius = 13
                icon_gap = 12
                total_w = icon_radius * 2 + icon_gap + line_w
                start_x = int((width - total_w) / 2)
                clock_cx = start_x + icon_radius
                clock_cy = line_y + 17
                draw.ellipse((clock_cx - icon_radius, clock_cy - icon_radius,
                              clock_cx + icon_radius, clock_cy + icon_radius), outline=muted, width=2)
                draw.line((clock_cx, clock_cy - 7, clock_cx, clock_cy, clock_cx + 5, clock_cy + 3), fill=muted, width=2)
                draw.text((start_x + icon_radius * 2 + icon_gap, line_y), line, font=footer_font, fill=muted)
            else:
                draw.text(((width - line_w) / 2, line_y), line, font=footer_font, fill=muted)
            line_y += meta_line_h
    return im

def render_ticket_chat(sheet):
    """Render a compact ticket for chat with even whitespace around it.

    The table itself keeps the paper layout, but the chat image has a complete
    white margin on all four sides and the table is centered; the right border
    is never cropped.
    """
    probe = dict(sheet)
    probe['calibration'] = {'printWidthMm': 175, 'formLengthMm': 93 if sheet.get('template') in ('weighing-compact-v2', 'weighing-compact-v3') else 99, 'printScale': 1}
    probe.pop('calibrationPattern', None)
    content = render_image(probe, chat=True).convert('RGB')
    # Crop to the actual drawn content (title, marks and the complete table
    # border), then add symmetric whitespace so nothing is clipped on the right.
    gray = content.convert('L')
    mask = gray.point(lambda value: 255 if value < 128 else 0)
    bbox = mask.getbbox()
    if not bbox:
        raise ValueError('empty ticket content')
    table = content.crop(bbox)
    padding = 56
    canvas = Image.new('RGB', (table.width + padding * 2, table.height + padding * 2), (255, 255, 255))
    canvas.paste(table, (padding, padding))
    return canvas

def render_image(sheet, chat=False):
    if sheet.get('template') == 'weighing-notice':
        return render_notice(sheet)
    if sheet.get('template') == 'weighing-chat-card':
        return render_chat_card(sheet)
    if sheet.get('template') == 'weighing-weight-card':
        return render_weight_card(sheet)
    width, scaled_width, scaled_height, offset_x, offset_y, _ = geometry(sheet, centered=not chat)
    content_width = width
    x_origin = 0
    template = sheet.get('template')
    current = template in ('weighing-compact-v2', 'weighing-compact-v3')
    v3 = template == 'weighing-compact-v3'
    top = 78 if v3 else (90 if current else 84)
    font_path = FONT
    normal = ImageFont.truetype(font_path, 28 if current else 24)
    title_font = ImageFont.truetype(font_path, 40 if current else 34)
    marks_font = ImageFont.truetype(font_path, 24 if v3 else (28 if current else 24))
    im = Image.new('1', (width, 576 if current else HEIGHT), 1)
    draw = ImageDraw.Draw(im)
    draw.text((x_origin + content_width // 2, 4 if v3 else 5), sheet['title'], font=title_font, fill=0, anchor='mt')
    marks = '  '.join(sheet.get('marks') or [])
    if marks:
        draw.text((x_origin + content_width - 10, 42 if v3 else 48), marks, font=marks_font, fill=0, anchor='rt')
    rows = sheet['rows']
    expected = 5 if sheet.get('calibrationPattern') or not current else 6
    if len(rows) != expected:
        raise ValueError('unsupported compact sheet row count')
    has_note = v3 and any(field.get('note') for row in rows for field in row)
    if v3:
        heights = [54, 66, 72, 126, 68, 96] if has_note else [54, 66, 72, 120, 70, 100]
    elif current and expected == 6:
        heights = [54, 66, 72, 120, 70, 100]
    else:
        heights = [94] * 5
    draw.rectangle((x_origin + 1, top, x_origin + content_width - 2, top + sum(heights)), outline=0, width=2)
    for row_no, row in enumerate(rows):
        if not 1 <= len(row) <= 3:
            raise ValueError('unsupported cell count')
        y = top + sum(heights[:row_no])
        row_height = heights[row_no]
        if row_no:
            draw.line((x_origin + 1, y, x_origin + content_width - 2, y), fill=0, width=2)

        if v3 and not sheet.get('calibrationPattern') and row_no == 3:
            note = next((field.get('note') for field in row if field.get('note')), '')
            note_top = y + 84
            label_font = ImageFont.truetype(font_path, 22)
            large_reading = len(row) == 1 and row[0].get('label', '').startswith('本次读数')
            weight_font = ImageFont.truetype(font_path, 58 if large_reading else (40 if len(row) == 3 and row[2].get('label', '').startswith('净重') else 38))
            for col, field in enumerate(row):
                left = x_origin + round(col * (content_width - 4) / len(row)) + 2
                right = x_origin + round((col + 1) * (content_width - 4) / len(row)) + 2
                if col:
                    draw.line((left, y, left, note_top if note else y + row_height), fill=0, width=2)
                if draw.textlength(field['value'], font=weight_font) > right - left - 24:
                    raise ValueError('weight exceeds cell width')
                center = (left + right) // 2
                if large_reading:
                    label_y, value_y, label_font_row = y + 26, y + 80, ImageFont.truetype(font_path, 24)
                else:
                    label_y, value_y, label_font_row = (y + 20 if note else y + 38), (y + 56 if note else y + 76), label_font
                draw.text((center, label_y), field['label'], font=label_font_row, fill=0, anchor='mm')
                draw.text((center, value_y), field['value'], font=weight_font, fill=0, anchor='mm', stroke_width=1)
            if note:
                draw.line((x_origin + 1, note_top, x_origin + content_width - 2, note_top), fill=0, width=2)
                note_font = None
                for size in (22, 20, 18):
                    candidate = ImageFont.truetype(font_path, size)
                    if draw.textlength(note, font=candidate) <= content_width - 24:
                        note_font = candidate
                        break
                if note_font is None:
                    raise ValueError('deduction note exceeds page width')
                draw.text((x_origin + content_width // 2, note_top + 22), note, font=note_font, fill=0, anchor='mm')
            continue

        for col, field in enumerate(row):
            left = x_origin + round(col * (content_width - 4) / len(row)) + 2
            right = x_origin + round((col + 1) * (content_width - 4) / len(row)) + 2
            if col:
                draw.line((left, y, left, y + row_height), fill=0, width=2)
            if current and not v3 and not sheet.get('calibrationPattern') and row_no == 3:
                label_font = ImageFont.truetype(font_path, 26)
                weight_font = ImageFont.truetype(font_path, 48 if col == 2 else 44)
                if draw.textlength(field['value'], font=weight_font) > right - left - 24:
                    raise ValueError('weight exceeds cell width')
                center = (left + right) // 2
                draw.text((center, y + 10), field['label'], font=label_font, fill=0, anchor='mt')
                draw.text((center, y + 49), field['value'], font=weight_font, fill=0, anchor='mt', stroke_width=1)
                continue
            text = field['label'] + ': ' + field['value']
            lines, line = [], ''
            for char in text:
                if draw.textlength(line + char, font=normal) > right - left - 24:
                    lines.append(line)
                    line = ''
                line += char
            lines.append(line)
            if len(lines) > 2 or current and len(lines) * 34 > row_height - 4:
                raise ValueError('field exceeds two-line cell; refusing truncation')
            for number, line in enumerate(lines):
                draw.text((left + 12, y + (row_height - len(lines) * 34) // 2 + number * 34), line, font=normal, fill=0)
    if draw.textlength(sheet['title'], font=title_font) > content_width - 24:
        raise ValueError('title exceeds page width')
    if draw.textlength(marks, font=marks_font) > content_width - 24:
        raise ValueError('marks exceed page width')
    if (scaled_width, scaled_height) != im.size:
        im = im.resize((scaled_width, scaled_height), Image.Resampling.NEAREST)
    if sheet.get('calibrationPattern'):
        calibration_pattern(im, font_path)
    if offset_x or offset_y:
        # Positive vertical offset adds blank paper above the image (moves it
        # down); negative offset reduces the centered top margin (moves it up).
        # It must never crop the title, marks, borders, or table contents.
        positioned = Image.new('1', (im.width + offset_x, im.height + offset_y), 1)
        positioned.paste(im, (offset_x, offset_y))
        return positioned
    return im

def escp(im, sheet):
    # Effective calibrated form length, 180 dpi square pixels. 24-row bands use the same ESC * 39
    # path already verified by the onsite QR test. No font alignment assumptions.
    _, _, _, _, _, form = geometry(sheet)
    out = bytearray(b'\x1b@\x1b(U\x01\x00\x0a\x1b(C\x02\x00' + bytes((form & 255, form >> 8)) + b'\x1bU\x01\x1b3\x18')
    pixels = im.load()
    for y in range(0, im.height, 24):
        for x in range(0, im.width, 128):
            count = min(128, im.width - x)
            out += b'\x1b*' + bytes((39, count & 255, count >> 8))
            for column in range(x, x + count):
                for byte in range(3):
                    value = 0
                    for bit in range(8):
                        row = y + byte * 8 + bit
                        if row < im.height and pixels[column, row] == 0:
                            value |= 1 << (7 - bit)
                    out.append(value)
        out += b'\r\n'
    out += b'\x1b2\x0c'
    return bytes(out)


if __name__ == '__main__':
    sheet = json.load(sys.stdin)
    png_mode = len(sys.argv) == 2 and sys.argv[1] == '--png'
    if png_mode:
        if sheet.get('template') in ('weighing-compact-v1', 'weighing-compact-v2', 'weighing-compact-v3'):
            image = render_ticket_chat(sheet)
        else:
            image = render_image(sheet).convert('RGB')
        image.save(sys.stdout.buffer, format='PNG', optimize=True)
    else:
        if sheet.get('template') not in ('weighing-compact-v1', 'weighing-compact-v2', 'weighing-compact-v3'):
            raise ValueError('only compact ticket templates can be printed on paper')
        image = render_image(sheet)
        if len(sys.argv) == 2:
            image.save(sys.argv[1])
        else:
            sys.stdout.buffer.write(escp(image, sheet))

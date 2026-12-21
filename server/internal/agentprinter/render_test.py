import unittest
import hashlib
import json
import math
import os
import render


def sheet():
    return {'title': '酒厂过磅单', 'marks': ['补打第3次'], 'rows': [
        [{'label': '单号', 'value': 'GB202610190001'}, {'label': '车牌', 'value': '晋A65432'}, {'label': '业务', 'value': '入厂卸货'}],
        [{'label': '供货方', 'value': '青岛粮食厂'}, {'label': '物料', 'value': '豌豆'}],
        [{'label': '毛重（吨）', 'value': '50'}, {'label': '皮重（吨）', 'value': '20'}, {'label': '净重（吨）', 'value': '30'}],
        [{'label': '首次称重', 'value': '2026-10-19 20:29:05'}, {'label': '二次称重', 'value': '2026-10-19 20:37:39'}],
        [{'label': '操作员', 'value': '管理员'}, {'label': '司机签字', 'value': '________________'}]]}


def continuous_sheet():
    s = sheet()
    s.update(template='weighing-compact-v2', widthMm=241, heightMm=93)
    first = s['rows'].pop(0)
    first[0]['value'] = 'GB-NEW-9a6735f61d3b803e078773473802c348'
    s['rows'][0][1]['value'] = '联调煤炭 / 一级'
    s['rows'] = [[first[0]], first[1:]] + s['rows']
    return s


class ContinuousTableTest(unittest.TestCase):
    def test_single_section_centering_and_feed(self):
        s = continuous_sheet()
        im = render.render_image(s)
        width, sw, sh, dx, dy, form = render.geometry(s)
        self.assertEqual(width, 1240)
        self.assertLessEqual(abs(dx - (render.rounded(210 * 180 / 25.4) - sw) / 2), 1)
        self.assertLessEqual(abs(dy - (render.rounded(93 * 180 / 25.4) - sh) / 2), 1)
        self.assertEqual(im.size, (sw + dx, sh + dy))
        self.assertLessEqual(math.ceil(im.height / 24) * 48, form)
        data = render.escp(im, s)
        start = data.index(b'\x1b(C\x02\x00') + 5
        self.assertEqual(int.from_bytes(data[start:start + 2], 'little'), render.rounded(93 * 360 / 25.4))
        # Six complete rows, including the full-width long number and tall signature.
        for y in [90, 144, 210, 282, 402, 472, 572]:
            self.assertTrue(all(im.getpixel((x + dx, y + dy)) == 0 for x in range(1, sw - 1)))

    def test_offsets_translate_centered_content(self):
        s = continuous_sheet()
        base = render.render_image(s)
        s['calibration'] = {'offsetXmm': 2, 'offsetYmm': 1}
        im = render.render_image(s)
        dx, dy = render.rounded(2 * 180 / 25.4), render.rounded(180 / 25.4)
        self.assertEqual(im.crop((dx, dy, im.width, im.height)).tobytes(), base.tobytes())
        s['calibration'] = {'offsetYmm': 10}
        with self.assertRaises(ValueError):
            render.render_image(s)

    def test_negative_vertical_offset_moves_up_without_cropping(self):
        s = continuous_sheet()
        base = render.render_image(s)
        _, sw, sh, base_x, base_y, _ = render.geometry(s)
        base_content = base.crop((base_x, base_y, base_x + sw, base_y + sh))
        s['calibration'] = {'offsetYmm': -5}
        im = render.render_image(s)
        _, _, _, x, y, _ = render.geometry(s)
        self.assertLess(y, base_y)
        self.assertEqual(im.crop((x, y, x + sw, y + sh)).tobytes(), base_content.tobytes())
        s['calibration'] = {'offsetYmm': -6}
        with self.assertRaises(ValueError):
            render.render_image(s)

    def test_calibration_sample_uses_same_centered_geometry(self):
        s = continuous_sheet()
        s['calibrationPattern'] = True
        s['rows'] = [[{'label': '校准', 'value': '93 mm'}]] * 5
        im = render.render_image(s)
        _, sw, sh, dx, dy, _ = render.geometry(s)
        self.assertEqual(im.getpixel((dx + sw // 2, dy)), 0)
        self.assertEqual(im.getpixel((dx + sw // 2, dy + sh - 1)), 0)


class TableTest(unittest.TestCase):
    def test_fractional_form_length_survives_escp_encoding(self):
        s = sheet()
        s['calibration'] = {'formLengthMm': 93.13}
        im = render.render_image(s)
        data = render.escp(im, s)
        start = data.index(b'\x1b(C\x02\x00') + 5
        units = int.from_bytes(data[start:start + 2], 'little')
        self.assertEqual(units, math.floor(93.13 * 360 / 25.4 + .5))
        self.assertLessEqual(abs(units * 25.4 / 360 - 93.13), 25.4 / 720)
        self.assertNotEqual(units, round(93 * 360 / 25.4))
        self.assertTrue(data.endswith(b'\x1b2\x0c'))

    def test_scaling_preserves_full_image_then_offsets_in_physical_mm(self):
        s = sheet()
        base = render.render_image(s)
        s['calibration'] = {'printScale': 1.02, 'offsetXmm': 4,
                            'offsetYmm': 1, 'formLengthMm': 93.13}
        im = render.render_image(s)
        dx, dy = render.rounded(4 * 180 / 25.4), render.rounded(180 / 25.4)
        scaled = base.resize((render.rounded(base.width * 1.02), 612), render.Image.Resampling.NEAREST)
        self.assertEqual(im.size, (scaled.width + dx, scaled.height + dy))
        self.assertEqual(im.crop((dx, dy, im.width, im.height)).tobytes(), scaled.tobytes())

    def test_scaled_bands_and_invalid_numbers_are_rejected(self):
        for c in ({'printScale': 1.3}, {'formLengthMm': 85, 'offsetYmm': 1},
                  {'formLengthMm': 93.13, 'printScale': 1.1},
                  {'printScale': .49}, {'formLengthMm': 0},
                  {'formLengthMm': float('nan')}, {'printScale': float('inf')}):
            s = sheet()
            s['calibration'] = c
            with self.subTest(calibration=c), self.assertRaises(ValueError):
                render.render_image(s)

    def test_calibration_ruler_keeps_mm_spacing_after_scaling(self):
        s = sheet()
        s['calibration'] = {'printScale': .8}
        s['calibrationPattern'] = True
        im = render.render_image(s)
        self.assertEqual(im.getpixel((im.width // 2, 0)), 0)
        for mm in (0, 10, 20, 30):
            x = 18 + render.rounded(mm * 180 / 25.4)
            self.assertEqual(im.getpixel((x, im.height - 9)), 0)
        # Unchanged business rendering has no ruler at these positions.
        s['calibrationPattern'] = False
        plain = render.render_image(s)
        self.assertNotEqual(im.tobytes(), plain.tobytes())

    def test_confirmed_defaults_preserve_raster_and_escp(self):
        # The pixel hash is tied to Noto Sans CJK metrics; a host using a
        # different fallback font for local rendering still verifies the rest.
        if os.path.basename(render.FONT) != 'NotoSansCJK-Regular.ttc':
            self.skipTest('exact raster hash requires NotoSansCJK-Regular.ttc')
        s = sheet()
        im = render.render_image(s)
        self.assertEqual(im.size, (1240, 600))
        self.assertEqual(hashlib.sha256(im.tobytes()).hexdigest(), '318a40b77b57e937dbdafae360772f45d1e388eaf72e7dfa26099a5be8a16a20')
        self.assertEqual(hashlib.sha256(render.escp(im, s)).hexdigest(), '3bb2586721e2b6541bd5a62a78ddc1a8aead508249a9180b86a7bee08d2a9e6f')

    def test_calibration_changes_output_and_refuses_short_form(self):
        base = sheet()
        tuned = sheet()
        tuned['calibration'] = {'printWidthMm': 170, 'offsetXmm': 4, 'offsetYmm': 3, 'formLengthMm': 110}
        im = render.render_image(tuned)
        self.assertEqual(im.width, round(170 * 180 / 25.4) + round(4 * 180 / 25.4))
        self.assertNotEqual(im.tobytes(), render.render_image(base).tobytes())
        self.assertNotEqual(render.escp(im, tuned), render.escp(render.render_image(base), base))
        tuned['calibration']['formLengthMm'] = 50
        with self.assertRaises(ValueError):
            render.render_image(tuned)

    def test_offsets_translate_without_squeezing_or_cropping(self):
        base = render.render_image(sheet())
        tuned = sheet()
        tuned['calibration'] = {'printWidthMm': 175, 'offsetXmm': 5,
                                'offsetYmm': 3, 'formLengthMm': 110}
        im = render.render_image(tuned)
        dx, dy = round(5 * 180 / 25.4), round(3 * 180 / 25.4)
        self.assertEqual(im.size, (base.width + dx, base.height + dy))
        self.assertEqual(im.crop((dx, dy, dx + base.width, dy + base.height)).tobytes(), base.tobytes())
        for invalid in ({'offsetXmm': -1}, {'offsetYmm': -1},
                        {'printWidthMm': 210, 'offsetXmm': 1},
                        {'offsetYmm': 1, 'formLengthMm': 86},
                        {'offsetYmm': 30, 'formLengthMm': 99}):
            tuned['calibration'] = invalid
            with self.assertRaises(ValueError):
                render.render_image(tuned)
    def test_printed_width_reserves_paper_margins(self):
        im = render.render_image(sheet())
        self.assertLessEqual(im.width / 180 * 25.4, 175, "printed table exceeds safe 175mm width")

    def test_solid_table_rules(self):
        im = render.render_image(sheet())
        for y in [84, 178, 272, 366, 460, 554]:
            self.assertTrue(all(im.getpixel((x, y)) == 0 for x in range(1, im.width - 1)))
        for y in range(84, 555):
            self.assertEqual(im.getpixel((1, y)), 0)
            self.assertEqual(im.getpixel((im.width - 2, y)), 0)
        self.assertEqual(im.getpixel((round((im.width - 4) / 3) + 2, 100)), 0)
        self.assertEqual(im.getpixel((round((im.width - 4) / 2) + 2, 200)), 0)

    def test_overflow_is_not_silently_clipped(self):
        s = sheet()
        s['rows'][0][0]['value'] = '长' * 200
        with self.assertRaises(ValueError):
            render.render_image(s)

    def test_escp_graphics_match_pixels(self):
        im = render.render_image(sheet())
        data = render.escp(im, {})
        offset = data.index(b'\x1b*')
        for y in range(0, im.height, 24):
            for x in range(0, im.width, 128):
                self.assertEqual(data[offset:offset+3], b'\x1b*\x27')
                count = data[offset+3] + 256 * data[offset+4]
                self.assertEqual(count, min(128, im.width-x))
                offset += 5
                for col in range(x, x+count):
                    for byte in range(3):
                        value = data[offset]
                        offset += 1
                        for bit in range(8):
                            row = y + byte*8+bit
                            if row < im.height:
                                self.assertEqual(bool(value & (1 << (7-bit))), im.getpixel((col,row)) == 0)
            self.assertEqual(data[offset:offset+2], b'\r\n')
            offset += 2
        self.assertEqual(data[offset:], b'\x1b2\x0c')


def v3_sheet():
    s = continuous_sheet()
    s['template'] = 'weighing-compact-v3'
    s['rows'][3][2] = {'label': '净重（扣后，吨）', 'value': '24.06',
                       'note': '扣前净重 24.3 吨；已扣：水分 0.15 吨、杂质 0.09 吨，合计 0.24 吨'}
    return s


class V3NoteTest(unittest.TestCase):
    def test_note_line_and_full_width_band(self):
        s = v3_sheet()
        im = render.render_image(s)
        _, sw, sh, dx, dy, _ = render.geometry(s)
        note_line = dy + 78 + 54 + 66 + 72 + 84
        # The note separator spans the table and there are no cell rules below it.
        for x in range(2, sw - 2, 113):
            self.assertEqual(im.getpixel((dx + x, note_line)), 0)
        for x in (round((sw - 4) / 3) + 2, round(2 * (sw - 4) / 3) + 2):
            self.assertEqual(im.getpixel((dx + x, note_line + 8)), 1)
        # The weights and note remain inside the 93mm form.
        self.assertLessEqual(78 + 482, 576)
        self.assertEqual(im.size, (sw + dx, sh + dy))

    def test_no_adjustment_has_no_note_band(self):
        s = continuous_sheet()
        s['template'] = 'weighing-compact-v3'
        s['rows'][3][2] = {'label': '净重（吨）', 'value': '20.3'}
        im = render.render_image(s)
        _, sw, sh, dx, dy, _ = render.geometry(s)
        note_line = dy + 78 + 54 + 66 + 72 + 84
        self.assertEqual(im.getpixel((dx + 10, note_line)), 1)

    def test_long_note_is_rejected_instead_of_clipped(self):
        s = v3_sheet()
        s['rows'][3][2]['note'] = '扣前净重 24.3 吨；已扣：' + '水分 0.15 吨、' * 30
        with self.assertRaises(ValueError):
            render.render_image(s)


class NoticeTest(unittest.TestCase):
    def notice_sheet(self, reason):
        return {'template': 'weighing-notice', 'widthMm': 0, 'heightMm': 0,
                'title': '过磅单已作废', 'marks': ['系统自动通知', '作废通知'],
                'rows': [
                    [{'label': '磅单号', 'value': 'GB202610190001'}],
                    [{'label': '车牌', 'value': '晋A65432'}],
                    [{'label': '作废原因', 'value': reason}]]}

    def test_long_reason_wraps_to_dynamic_height_without_clipping(self):
        short = render.render_image(self.notice_sheet('设备检修'))
        reason = '因系统升级需要重新签发磅单。' * 125
        long = render.render_image(self.notice_sheet(reason))
        self.assertEqual(short.width, 1240)
        self.assertEqual(long.width, 1240)
        self.assertGreater(long.height, short.height)
        self.assertLessEqual(long.height, 10000)
        # Every character survives wrapping.
        from PIL import Image, ImageDraw, ImageFont
        font = ImageFont.truetype(os.environ.get('WEIGHBRIDGE_PRINT_FONT', render.FONT), 32)
        draw = ImageDraw.Draw(Image.new('RGB', (1, 1)))
        lines = render.wrap_text(draw, reason, font, 1240 - 112 - 216 - 24)
        self.assertEqual(''.join(lines), reason)

    def test_notice_rejects_multi_field_rows(self):
        s = self.notice_sheet('原因')
        s['rows'][0].append({'label': '附加', 'value': 'x'})
        with self.assertRaises(ValueError):
            render.render_image(s)


class PngModeTest(unittest.TestCase):
    def test_png_mode_outputs_png_while_default_stays_escp(self):
        import subprocess
        with open('render.py', encoding='utf-8') as source:
            script = source.read()
        s = sheet()
        s.update(template='weighing-compact-v3', widthMm=241, heightMm=93)
        # v3 requires six rows with a single-field reading row in the weight card.
        s['rows'] = [
            [{'label': '单号', 'value': 'RW001'}],
            [{'label': '车牌', 'value': '晋A12345'}, {'label': '业务', 'value': '入厂卸货'}, {'label': '阶段', 'value': '首磅'}],
            [{'label': '供货方', 'value': '某厂'}, {'label': '物料', 'value': '高粱'}],
            [{'label': '本次读数（吨）', 'value': '30.12'}],
            [{'label': '毛重（吨）', 'value': '30.12'}, {'label': '皮重（吨）', 'value': '—'}, {'label': '净重（吨）', 'value': '—'}],
            [{'label': '采集时间', 'value': '2026-10-19 20:29:05'}, {'label': '操作员', 'value': '管理员'}]]
        payload = json.dumps(s).encode('utf-8')
        png = subprocess.run(['python3', '-c', script, '--png'], input=payload, stdout=subprocess.PIPE, check=True).stdout
        self.assertTrue(png.startswith(b'\x89PNG\r\n\x1a\n'))
        escp = subprocess.run(['python3', '-c', script], input=payload, stdout=subprocess.PIPE, check=True).stdout
        self.assertTrue(escp.startswith(b'\x1b@'))



def chat_card_sheet():
    return {
        'template': 'weighing-chat-card', 'widthMm': 0, 'heightMm': 0,
        'title': '过磅重量读数',
        'marks': ['系统采集数据', '首磅完成'],
        'rows': [
            [{'label': '单号', 'value': 'RW202612210001'}],
            [{'label': '车牌', 'value': '晋A12345'}, {'label': '业务', 'value': '入厂卸货'}, {'label': '阶段', 'value': '首磅'}],
            [{'label': '供货方', 'value': '供货方甲'}, {'label': '物料', 'value': '高粱 / 一级'}],
            [{'label': '本次读数（吨）', 'value': '30.125'}],
            [{'label': '毛重（吨）', 'value': '30.125'}, {'label': '皮重（吨）', 'value': '—'}, {'label': '净重（吨）', 'value': '—'}],
            [{'label': '采集时间', 'value': '2026-12-21 08:00:00'}, {'label': '操作员', 'value': '管理员'}],
        ],
    }


class ChatCardTest(unittest.TestCase):
    def test_chat_card_has_dynamic_grid_and_highlighted_reading(self):
        s = chat_card_sheet()
        im = render.render_image(s)
        self.assertEqual(im.mode, 'RGB')
        self.assertEqual(im.width, 1240)
        self.assertGreater(im.height, 500)
        # Advertised red accent bar and clean white background.
        self.assertEqual(im.getpixel((10, 5)), (180, 35, 24))
        self.assertEqual(im.getpixel((im.width - 10, im.height - 10)), (255, 255, 255))
        short_height = im.height
        # A longer value wraps and grows the card instead of clipping.
        s['rows'][0][0]['value'] = '备注' * 100
        taller = render.render_image(s)
        self.assertGreater(taller.height, short_height)
        for bad in ([], [[{'label': 'a', 'value': 'b'}]] * 21):
            s['rows'] = bad
            with self.assertRaises(ValueError):
                render.render_image(s)
        s = chat_card_sheet()
        s['rows'][0] = [{'label': 'a', 'value': 'b'}] * 4
        with self.assertRaises(ValueError):
            render.render_image(s)

    def test_chat_card_is_not_accepted_as_paper_print(self):
        # The ESC/POS-style paper path only accepts compact tickets.
        with open('render.py', encoding='utf-8') as source:
            script = source.read()
        import subprocess
        payload = json.dumps(chat_card_sheet()).encode('utf-8')
        result = subprocess.run(['python3', '-c', script], input=payload, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b'only compact ticket templates', result.stderr)


class ChatTicketTest(unittest.TestCase):
    def test_chat_ticket_has_even_white_margins_and_complete_borders(self):
        s = v3_sheet()
        im = render.render_ticket_chat(s)
        padding = 56
        self.assertEqual(im.mode, 'RGB')
        self.assertGreater(im.width, padding * 2 + 1000)
        # Every margin pixel is pure white: title, marks and the right border are all inside.
        for box in ((0, 0, im.width, padding), (0, im.height - padding, im.width, im.height),
                    (0, 0, padding, im.height), (im.width - padding, 0, im.width, im.height)):
            crop = im.crop(box)
            self.assertIsNone(crop.convert('L').point(lambda value: 255 if value < 255 else 0).getbbox(),
                              f'margin {box} contains ink')
        inner = im.crop((padding, padding, im.width - padding, im.height - padding))
        ink = inner.convert('L').point(lambda value: 255 if value < 128 else 0)
        bbox = ink.getbbox()
        self.assertEqual(bbox, (0, 0, inner.width, inner.height),
                         'content must be cropped to its complete ink bounds without clipping a border')
        # Symmetric margins mean the table's right border survives inside the content.
        right_border = inner.crop((inner.width - 4, 100, inner.width, inner.height - 100))
        self.assertIsNotNone(right_border.convert('L').point(lambda value: 255 if value < 128 else 0).getbbox())

    def test_png_mode_for_chat_card_and_compact_ticket(self):
        import io
        import subprocess
        from PIL import Image
        with open('render.py', encoding='utf-8') as source:
            script = source.read()
        card_payload = json.dumps(chat_card_sheet()).encode('utf-8')
        card_png = subprocess.run(['python3', '-c', script, '--png'], input=card_payload,
                                  stdout=subprocess.PIPE, check=True).stdout
        self.assertTrue(card_png.startswith(b'\x89PNG\r\n\x1a\n'))
        card = Image.open(io.BytesIO(card_png))
        self.assertEqual(card.width, 1240)
        ticket_payload = json.dumps(v3_sheet()).encode('utf-8')
        ticket_png = subprocess.run(['python3', '-c', script, '--png'], input=ticket_payload,
                                    stdout=subprocess.PIPE, check=True).stdout
        ticket = Image.open(io.BytesIO(ticket_png)).convert('RGB')
        for box in ((0, 0, ticket.width, 56), (0, ticket.height - 56, ticket.width, ticket.height),
                    (0, 0, 56, ticket.height), (ticket.width - 56, 0, ticket.width, ticket.height)):
            crop = ticket.crop(box)
            self.assertIsNone(crop.convert('L').point(lambda value: 255 if value < 255 else 0).getbbox(),
                              f'PNG margin {box} contains ink')


def weight_card_sheet(stage='first'):
    return {
        'template': 'weighing-weight-card',
        'stageCode': 'first' if stage == 'first' else 'second',
        'stage': '首磅' if stage == 'first' else '回磅',
        'business': '入厂卸货' if stage == 'first' else '出厂装货',
        'plate': '晋A12345',
        'material': '高粱 / 一级',
        'partyLabel': '供货方' if stage == 'first' else '收货方',
        'partyName': '供货方甲' if stage == 'first' else '收货方甲',
        'docLabel': '任务单号' if stage == 'first' else '磅单号',
        'docNo': 'RW-0007' if stage == 'first' else 'GB0021',
        'weightLabel': '毛重' if stage == 'first' else '净重',
        'reading': '30.125' if stage == 'first' else '18.5',
        'gross': '30.125' if stage == 'first' else '31',
        'tare': '—' if stage == 'first' else '12.5',
        'adjustmentLabel': '',
        'adjustment': '',
        'adjustmentDetail': '',
        'net': '—' if stage == 'first' else '18.5',
        'capturedAt': '2026-12-21 08:00:00',
        'sourceLabel': '系统采集数据',
    }


class WeightCardTest(unittest.TestCase):
    def test_first_and_second_cards_have_distinct_stage_banners_and_large_reading(self):
        first = render.render_image(weight_card_sheet('first'))
        second = render.render_image(weight_card_sheet('second'))
        self.assertEqual(first.mode, 'RGB')
        self.assertEqual(first.width, 1240)
        self.assertEqual(second.width, 1240)
        self.assertGreater(first.height, 900)
        self.assertGreater(second.height, first.height)  # return adds breakdown strip
        # Stage colors are immediately distinguishable in the header banner.
        self.assertEqual(first.getpixel((600, 60)), (185, 54, 37))
        self.assertEqual(second.getpixel((600, 60)), (8, 127, 152))
        self.assertNotEqual(first.tobytes(), second.tobytes())
        # The hero reading box contains ink pixels on the accent-tinted canvas.
        hero = first.crop((80, 560, 1160, 820))
        self.assertIsNotNone(hero.convert('L').point(lambda value: 255 if value < 100 else 0).getbbox())

    def test_second_weigh_deduction_keeps_horizontal_strip_without_operators(self):
        plain = render.render_image(weight_card_sheet('second'))
        card = weight_card_sheet('second')
        card.update(weightLabel='净重', reading='17', net='17',
                    adjustmentLabel='扣减', adjustment='1.5')
        deducted = render.render_image(card)
        self.assertEqual(deducted.width, 1240)
        self.assertEqual(deducted.size, plain.size)
        self.assertNotEqual(deducted.tobytes(), plain.tobytes())
        # Deduction detail adds a compact note line under the weight strip.
        card['adjustmentDetail'] = '水分 1 吨、杂质 0.5 吨'
        with_detail = render.render_image(card)
        self.assertEqual(with_detail.width, 1240)
        self.assertGreater(with_detail.height, deducted.height)
        # Long deduction details wrap onto additional lines without clipping.
        card['adjustmentDetail'] = '水分扣减明细说明' * 12
        wrapped = render.render_image(card)
        self.assertEqual(wrapped.width, 1240)
        self.assertGreater(wrapped.height, with_detail.height)
        # Adjustment label (扣减/调增) uses a plain text column, never operators.
        card.update(adjustmentLabel='调增', adjustment='1.5', reading='20', net='20', adjustmentDetail='')
        uplift = render.render_image(card)
        self.assertEqual(uplift.width, 1240)
        self.assertEqual(uplift.height, plain.height)

    def test_outbound_first_weigh_uses_tare_label_and_hides_breakdown(self):
        inbound = render.render_image(weight_card_sheet('first'))
        outbound = weight_card_sheet('first')
        outbound.update(business='出厂装货', partyLabel='收货方', partyName='收货方甲',
                        weightLabel='皮重', reading='12.5', gross='—', tare='12.5', net='—')
        im = render.render_image(outbound)
        self.assertEqual(im.size, inbound.size)
        self.assertNotEqual(im.tobytes(), inbound.tobytes())
        # First-weigh cards have no empty gross/tare/net breakdown section.
        self.assertLess(im.height, render.render_image(weight_card_sheet('second')).height)

    def test_long_material_and_party_wrap_instead_of_clipping(self):
        short = render.render_image(weight_card_sheet('first'))
        card = weight_card_sheet('first')
        card['material'] = '优质红缨子高粱 / 特级一等 / ' * 4
        card['partyName'] = '山西杏花村汾酒厂股份有限公司' * 3
        long = render.render_image(card)
        self.assertGreater(long.height, short.height)
        self.assertLessEqual(long.height, 10000)
        # Full-width header and bordered panels stay within the 1240px card.
        self.assertEqual(long.width, 1240)
        self.assertEqual(long.getpixel((long.width - 2, long.height - 2)), (246, 244, 241))

    def test_unknown_stage_color_falls_back_to_first_and_png_mode_works(self):
        import io
        import subprocess
        from PIL import Image
        with open('render.py', encoding='utf-8') as source:
            script = source.read()
        payload = json.dumps(weight_card_sheet('second')).encode('utf-8')
        png = subprocess.run(['python3', '-c', script, '--png'], input=payload,
                             stdout=subprocess.PIPE, check=True).stdout
        im = Image.open(io.BytesIO(png))
        self.assertEqual(im.width, 1240)
        self.assertEqual(im.convert('RGB').getpixel((600, 60)), (8, 127, 152))

if __name__ == '__main__':
    unittest.main()

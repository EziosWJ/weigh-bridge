import type { PrintSheet } from '@/types/weighing';
import './ticket-sheet.css';

export function TicketSheet({ sheet }: { sheet: PrintSheet }) {
  const current = sheet.template === 'weighing-compact-v2' || sheet.template === 'weighing-compact-v3';
  const hasNote = sheet.rows.some(row => row.some(field => field.note));
  const v3 = sheet.template === 'weighing-compact-v3' && hasNote;
  return <div className="ticket-sheet-scroll" tabIndex={0} role="region" aria-label="纸质过磅单预览">
    <article className={`weighing-ticket-sheet${current ? ' ticket-sheet-continuous' : ''}${v3 ? ' ticket-sheet-v3' : ''}`} aria-label="精简过磅单">
      <div className="ticket-sheet-content">
        <h2>{sheet.title}</h2>
        <p className="ticket-sheet-marks">{sheet.marks.join(' · ') || '\u00a0'}</p>
        <div className="ticket-sheet-rows">{sheet.rows.map((row, index) => {
          const note = row.find(field => field.note)?.note;
          const weights = current && index === 3;
          return <div className={`ticket-sheet-row${weights ? ' ticket-sheet-weights' : ''}${current && index === 5 ? ' ticket-sheet-signature' : ''}${note ? ' ticket-sheet-row-with-note' : ''}`} key={index}>
            {row.map(field => <div className={`ticket-sheet-field${field.label.startsWith('净重') ? ' ticket-sheet-field-net' : ''}`} key={field.label}><span>{field.label}{weights ? '' : '：'}</span><strong>{field.value}</strong></div>)}
            {note && <div className="ticket-sheet-note">{note}</div>}
          </div>;
        })}</div>
      </div>
    </article>
  </div>;
}

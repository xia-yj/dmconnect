import { AlertTriangle, Copy, Filter, Rows3, Trash2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import type { ColumnMetadata, ResultTable } from "../types";

/** Soft cap for what we paint into each cell; full text stays in title/edit. */
export const CELL_DISPLAY_MAX_CHARS = 200;

export function displayValue(value: unknown): string {
  if (value === null || value === undefined) return "NULL";
  if (typeof value === "object") return JSON.stringify(value);
  return String(value).replace(/^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2}(?:\.\d+)?)(Z|[+-]\d{2}:?\d{2})?$/, "$1 $2$3");
}

/** Short label for grid cells so wide/long results do not flood the DOM. */
export function displayCellValue(value: unknown, maxChars = CELL_DISPLAY_MAX_CHARS): string {
  const full = displayValue(value);
  if (full.length <= maxChars) return full;
  return `${full.slice(0, maxChars)}…`;
}

function editorValue(value: unknown): string {
  if (value === null || value === undefined) return "";
  return typeof value === "object" ? JSON.stringify(value) : String(value);
}

function copyText(value: unknown): string {
  return value === null || value === undefined ? "" : displayValue(value);
}

const NUMERIC_TYPE = /^(?:TINYINT|BYTE|SMALLINT|INT|INTEGER|BIGINT|DEC|DECIMAL|NUMERIC|NUMBER|REAL|FLOAT|DOUBLE|DOUBLE PRECISION|BIT)\b/i;

/** 估算文本的显示宽度：中日韩字符按两个字符宽计算。 */
function textUnits(text: string): number {
  let units = 0;
  for (const char of text.slice(0, 60)) units += /[⺀-鿿＀-￯]/.test(char) ? 2 : 1;
  return units;
}

const MIN_COLUMN_WIDTH = 56;
const MAX_AUTO_WIDTH = 360;

// 按样式表里的字号估算：表头 12.5px 半粗体（另留出筛选按钮），注释行 11px，单元格 12.5px 等宽字体。
function defaultWidths(table: ResultTable): number[] {
  const sample = table.rows.slice(0, 60);
  return table.columns.map((column, index) => {
    const header = Math.max(textUnits(column.label) * 9 + 46, textUnits(`${column.remarks ?? ""} · ${column.typeName}`) * 6 + 24);
    const content = sample.reduce((widest, row) => Math.max(widest, textUnits(displayCellValue(row[index], 60)) * 7.7 + 24), 0);
    return Math.round(Math.min(MAX_AUTO_WIDTH, Math.max(MIN_COLUMN_WIDTH + 24, header, content)));
  });
}

interface DataGridProps {
  table: ResultTable;
  rowOffset?: number;
  onEditCell?: (rowIndex: number, column: ColumnMetadata, value: string | null) => void;
  isColumnEditable?: (column: ColumnMetadata, rowIndex: number) => boolean;
  editedCellKeys?: Set<string>;
  onDeleteRow?: (rowIndex: number) => void;
  canDeleteRow?: (rowIndex: number) => boolean;
  deleteRowLabel?: (rowIndex: number) => string;
  draftRows?: unknown[][];
  selectedRows?: ReadonlySet<number>;
  pendingDeleteRows?: ReadonlySet<number>;
  onToggleRow?: (rowIndex: number, additive: boolean) => void;
  onColumnFilter?: (column: ColumnMetadata) => void;
  filteredColumns?: Set<string>;
  /** 放在底部状态栏最右侧的内容，例如分页器，省得表格下面再叠一条栏。 */
  footer?: ReactNode;
}

export function DataGrid({ table, rowOffset = 0, onEditCell, isColumnEditable = () => true, editedCellKeys = new Set(), onDeleteRow, canDeleteRow, deleteRowLabel, draftRows = [], selectedRows, pendingDeleteRows = new Set(), onToggleRow, onColumnFilter, filteredColumns = new Set(), footer }: DataGridProps) {
  const [editing, setEditing] = useState<{ rowIndex: number; columnIndex: number; value: string } | null>(null);
  const [internalSelectedRows, setInternalSelectedRows] = useState<Set<number>>(new Set());
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number; rowIndex: number; columnIndex: number } | null>(null);
  const [activeCell, setActiveCell] = useState<{ rowIndex: number; columnIndex: number } | null>(null);
  const [copied, setCopied] = useState("");
  const contextMenuRef = useRef<HTMLDivElement | null>(null);
  const shellRef = useRef<HTMLDivElement | null>(null);
  const activeSelectedRows = selectedRows ?? internalSelectedRows;
  const allRows = useMemo(() => [...table.rows, ...draftRows], [table.rows, draftRows]);

  const columnSignature = table.columns.map(column => `${column.label}:${column.typeName}`).join("|");
  const [widths, setWidths] = useState<number[]>(() => defaultWidths(table));
  useEffect(() => { setWidths(defaultWidths(table)); }, [columnSignature]); // eslint-disable-line react-hooks/exhaustive-deps
  const numericColumns = useMemo(() => table.columns.map(column => NUMERIC_TYPE.test(column.typeName)), [columnSignature]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    setInternalSelectedRows(new Set());
    setContextMenu(null);
    setActiveCell(null);
  }, [table.rows]);

  useEffect(() => {
    if (!contextMenu) return;
    const close = (event: MouseEvent) => {
      if (event.button !== 0 || contextMenuRef.current?.contains(event.target as Node)) return;
      setContextMenu(null);
    };
    const closeOnBlur = () => setContextMenu(null);
    window.addEventListener("mousedown", close);
    window.addEventListener("blur", closeOnBlur);
    return () => { window.removeEventListener("mousedown", close); window.removeEventListener("blur", closeOnBlur); };
  }, [contextMenu]);

  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(""), 1600);
    return () => window.clearTimeout(timer);
  }, [copied]);

  function writeClipboard(text: string, label: string) {
    void navigator.clipboard?.writeText(text).then(() => setCopied(label)).catch(() => setCopied("复制失败"));
  }

  function copyCell(rowIndex: number, columnIndex: number) {
    writeClipboard(copyText(allRows[rowIndex]?.[columnIndex]), "已复制单元格");
  }

  function copyRows(rowIndexes: number[]) {
    const lines = rowIndexes.sort((a, b) => a - b).map(index => (allRows[index] ?? []).map(copyText).join("\t"));
    writeClipboard(lines.join("\n"), rowIndexes.length > 1 ? `已复制 ${rowIndexes.length} 行` : "已复制整行");
  }

  function commitEdit() {
    if (!editing || !onEditCell) return;
    onEditCell(editing.rowIndex, table.columns[editing.columnIndex], editing.value.trim().toUpperCase() === "NULL" ? null : editing.value);
    setEditing(null);
  }
  function toggleRow(rowIndex: number, additive: boolean) {
    if (onToggleRow) {
      onToggleRow(rowIndex, additive);
      return;
    }
    setInternalSelectedRows(current => {
      if (!additive) return new Set([rowIndex]);
      const next = new Set(current);
      if (next.has(rowIndex)) next.delete(rowIndex);
      else next.add(rowIndex);
      return next;
    });
  }

  function startResize(event: ReactPointerEvent, columnIndex: number) {
    event.preventDefault();
    event.stopPropagation();
    const startX = event.clientX;
    const startWidth = widths[columnIndex];
    const move = (moveEvent: PointerEvent) => {
      const next = Math.max(MIN_COLUMN_WIDTH, Math.round(startWidth + moveEvent.clientX - startX));
      setWidths(current => current.map((width, index) => index === columnIndex ? next : width));
    };
    const stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", stop);
      document.body.classList.remove("column-resizing");
    };
    document.body.classList.add("column-resizing");
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", stop);
  }

  function autoFit(columnIndex: number) {
    const fitted = defaultWidths({ ...table, rows: allRows })[columnIndex];
    setWidths(current => current.map((width, index) => index === columnIndex ? Math.max(fitted, MIN_COLUMN_WIDTH) : width));
  }

  const rowNumberWidth = Math.max(40, String(rowOffset + allRows.length).length * 8 + 18);
  const tableWidth = rowNumberWidth + widths.reduce((sum, width) => sum + width, 0);
  const activeColumn = activeCell ? table.columns[activeCell.columnIndex] : null;
  const activeValue = activeCell ? allRows[activeCell.rowIndex]?.[activeCell.columnIndex] : undefined;

  return (
    <div className="data-grid-shell" ref={shellRef} tabIndex={-1} onKeyDown={event => {
      if (editing || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "c") return;
      if (window.getSelection()?.toString()) return;
      if (activeCell) { event.preventDefault(); copyCell(activeCell.rowIndex, activeCell.columnIndex); }
      else if (activeSelectedRows.size > 0) { event.preventDefault(); copyRows([...activeSelectedRows]); }
    }}>
      <div className="data-grid-scroll">
        <table className="data-grid" style={{ width: tableWidth }}>
          <colgroup><col style={{ width: rowNumberWidth }} />{widths.map((width, index) => <col key={index} style={{ width }} />)}</colgroup>
          <thead><tr><th className="row-number">#</th>{table.columns.map((column, index) => {
            const filtered = filteredColumns.has(column.name) || filteredColumns.has(column.label);
            const detail = [column.remarks?.trim(), column.typeName].filter(Boolean).join(" · ");
            return <th key={`${column.label}-${index}`} className={numericColumns[index] ? "num" : undefined} title={`${column.label}\n${column.remarks ? `${column.remarks}\n` : ""}${column.typeName}${column.nullable ? " · 可空" : " · 非空"}`}>
              <span className="grid-column-heading"><span>{column.label}</span>{onColumnFilter && <button type="button" className={filtered ? "active" : ""} title={`筛选 ${column.label}`} aria-label={`筛选 ${column.label}`} onClick={event => { event.stopPropagation(); onColumnFilter(column); }}><Filter size={11} /></button>}</span>
              <small>{detail}</small>
              <i className="column-resizer" onPointerDown={event => startResize(event, index)} onDoubleClick={() => autoFit(index)} title="拖动调整列宽，双击自适应" />
            </th>;
          })}</tr></thead>
          <tbody>
            {allRows.map((row, rowIndex) => {
              const isDraftRow = rowIndex >= table.rows.length;
              const isPendingDelete = pendingDeleteRows.has(rowIndex);
              const isSelected = activeSelectedRows.has(rowIndex);
              const rowClassName = [isSelected ? "selected-row" : "", isDraftRow ? "draft-row" : "", isPendingDelete ? "pending-delete-row" : ""].filter(Boolean).join(" ");
              return <tr key={rowIndex} className={rowClassName} aria-selected={isSelected} onClick={event => { toggleRow(rowIndex, event.metaKey || event.ctrlKey); setContextMenu(null); }} onContextMenu={event => {
                event.preventDefault();
                const cell = (event.target as HTMLElement).closest<HTMLTableCellElement>("td[data-col]");
                const columnIndex = cell ? Number(cell.dataset.col) : -1;
                if (columnIndex >= 0) setActiveCell({ rowIndex, columnIndex });
                toggleRow(rowIndex, activeSelectedRows.has(rowIndex) || event.metaKey || event.ctrlKey);
                setContextMenu({ x: event.clientX, y: event.clientY, rowIndex, columnIndex });
              }}><td className="row-number">{rowOffset + rowIndex + 1}</td>{row.map((value, columnIndex) => {
                const isEditing = editing?.rowIndex === rowIndex && editing.columnIndex === columnIndex;
                const isActive = activeCell?.rowIndex === rowIndex && activeCell.columnIndex === columnIndex;
                const cellKey = `${rowIndex}:${columnIndex}`;
                const editable = Boolean(onEditCell) && !isPendingDelete && isColumnEditable(table.columns[columnIndex], rowIndex);
                const fullText = value == null ? "NULL" : displayValue(value);
                const title = isPendingDelete ? "已标记删除，保存后生效" : (editable ? (fullText === "NULL" ? "双击编辑" : `双击编辑\n${fullText}`) : fullText);
                const className = [editable ? "editable-cell" : "", editedCellKeys.has(cellKey) ? "edited-cell" : "", numericColumns[columnIndex] ? "num" : "", isActive ? "selected-cell" : ""].filter(Boolean).join(" ");
                return <td key={columnIndex} data-col={columnIndex} className={className || undefined} title={title} tabIndex={-1} onClick={() => {
                  setActiveCell({ rowIndex, columnIndex });
                  if (editable && isDraftRow && !isEditing) setEditing({ rowIndex, columnIndex, value: editorValue(value) });
                }} onDoubleClick={() => {
                  if (editable && !isEditing) setEditing({ rowIndex, columnIndex, value: editorValue(value) });
                }} onKeyDown={event => {
                  if (!editable || isEditing || event.metaKey || event.ctrlKey || event.altKey) return;
                  if (event.key === "Enter" || event.key === "F2") { event.preventDefault(); setEditing({ rowIndex, columnIndex, value: editorValue(value) }); }
                  else if (event.key.length === 1) { event.preventDefault(); setEditing({ rowIndex, columnIndex, value: event.key }); }
                }}>
                  {isEditing
                    ? <input className="grid-cell-editor" autoFocus value={editing.value} onChange={event => setEditing({ ...editing, value: event.target.value })} onKeyDown={event => { event.stopPropagation(); if (event.key === "Enter") commitEdit(); if (event.key === "Escape") setEditing(null); }} onBlur={commitEdit} />
                    : value == null && !isDraftRow ? <span className="null-value">NULL</span> : <span>{isDraftRow && (value == null || value === "") ? "" : displayCellValue(value)}</span>}
                </td>;
              })}</tr>;
            })}
          </tbody>
        </table>
        {table.rows.length === 0 && draftRows.length === 0 && <div className="empty-grid"><Rows3 size={22} /><span>没有数据行</span></div>}
      </div>
      {contextMenu && <div ref={contextMenuRef} className="grid-context-menu" style={{ left: contextMenu.x, top: contextMenu.y }} onMouseDown={event => event.stopPropagation()}>
        {contextMenu.columnIndex >= 0 && <button onClick={() => { copyCell(contextMenu.rowIndex, contextMenu.columnIndex); setContextMenu(null); }}><Copy size={13} />复制值</button>}
        <button onClick={() => { copyRows(activeSelectedRows.has(contextMenu.rowIndex) ? [...activeSelectedRows] : [contextMenu.rowIndex]); setContextMenu(null); }}><Copy size={13} />{activeSelectedRows.size > 1 && activeSelectedRows.has(contextMenu.rowIndex) ? `复制选中的 ${activeSelectedRows.size} 行` : "复制整行"}</button>
        {onDeleteRow && <>
          <hr />
          <button className="danger" disabled={canDeleteRow != null && !canDeleteRow(contextMenu.rowIndex)} onClick={() => { onDeleteRow(contextMenu.rowIndex); setContextMenu(null); }}><Trash2 size={13} />{canDeleteRow == null || canDeleteRow(contextMenu.rowIndex) ? (deleteRowLabel?.(contextMenu.rowIndex) ?? "删除此行") : "无主键，无法删除"}</button>
        </>}
      </div>}
      <div className={`grid-status${table.truncated ? " warning" : ""}`}>
        {table.truncated ? <AlertTriangle size={12} /> : <Rows3 size={12} />}
        <span>{table.rows.length + draftRows.length} 行 · {table.columns.length} 列{table.truncated ? " · 已达到结果上限，数据已截断" : ""}</span>
        {activeColumn && <span className="grid-status-cell" title={copyText(activeValue)}><b>{activeColumn.label}</b>{activeValue == null ? "NULL" : displayCellValue(activeValue, 80)}</span>}
        {copied
          ? <small className="grid-status-copied">{copied}</small>
          : pendingDeleteRows.size > 0
            ? <small className="pending-delete-hint">已标记删除 {pendingDeleteRows.size} 行，保存后生效</small>
            : <small>{onEditCell ? "双击编辑 · ⌘C 复制 · ⌘S 保存" : "⌘C 复制单元格 · 右键更多"}</small>}
        {footer}
      </div>
    </div>
  );
}

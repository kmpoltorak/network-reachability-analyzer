import { useEffect, useRef, useState } from "react";
import { Feedback, FieldLabel } from "./components";

export function FileDrop({
  id,
  label,
  help,
  onChange,
}: {
  id: string;
  label: string;
  help: string;
  onChange: (text: string) => void;
}) {
  const [dragging, setDragging] = useState(false);
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  const [reading, setReading] = useState(false);
  const generation = useRef(0);
  useEffect(
    () => () => {
      generation.current++;
    },
    [],
  );

  const read = async (files: File[]) => {
    if (!files.length) return;
    const current = ++generation.current;
    setName("");
    setError("");
    setReading(false);
    // Invalidate the old content and preview even when the new file is rejected.
    onChange("");
    if (files.length !== 1) {
      setError("Choose one file at a time");
      return;
    }
    const file = files[0];
    if (file.size > 1048576) {
      setError("File exceeds 1 MiB");
      return;
    }
    setReading(true);
    try {
      const text = await file.text();
      // A slower previous selection must not replace the most recent file.
      if (current !== generation.current) return;
      setName(file.name);
      onChange(text);
    } catch {
      if (current === generation.current)
        setError("Could not read the file. Try choosing it again.");
    } finally {
      if (current === generation.current) setReading(false);
    }
  };

  return (
    <div className="import-file">
      <FieldLabel htmlFor={id} label={label} help={help} />
      <div
        className={`file-drop ${dragging ? "dragging" : ""}`}
        onDragOver={(event) => {
          event.preventDefault();
          event.dataTransfer.dropEffect = "copy";
          setDragging(true);
        }}
        onDragLeave={(event) => {
          if (
            !(event.relatedTarget instanceof Node) ||
            !event.currentTarget.contains(event.relatedTarget)
          )
            setDragging(false);
        }}
        onDrop={(event) => {
          event.preventDefault();
          setDragging(false);
          void read(Array.from(event.dataTransfer.files));
        }}
      >
        <input
          id={id}
          className="file-drop-input"
          aria-describedby={`${id}-help`}
          type="file"
          onChange={(event) => {
            void read(Array.from(event.target.files ?? []));
            event.target.value = "";
          }}
        />
        <span className="file-drop-icon" aria-hidden="true">
          ↑
        </span>
        <strong>Drop a file here or click to browse</strong>
        <span className="muted">One file · up to 1 MiB</span>
        <span className="file-drop-name" role="status">
          {reading ? "Reading file…" : name || "No file selected"}
        </span>
      </div>
      <Feedback error={error} />
    </div>
  );
}

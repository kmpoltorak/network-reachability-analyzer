import { useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import { FileDrop } from "./FileDrop";

afterEach(cleanup);

function ImportFile() {
  const [text, setText] = useState("previous content");
  return (
    <>
      <FileDrop
        id="targets"
        label="Targets file"
        help="Choose the targets to validate before importing."
        onChange={setText}
      />
      <textarea aria-label="Import content" value={text} readOnly />
    </>
  );
}

// jsdom does not implement File.text; retain native File size/name and simulate I/O.
function file(name: string, text: () => Promise<string>, size = 1) {
  const result = new File([new Uint8Array(size)], name);
  Object.defineProperty(result, "text", { value: text });
  return result;
}

test("rejected selections clear old content and report one-file and size errors", () => {
  render(<ImportFile />);
  const input = screen.getByLabelText("Targets file");
  const first = file("first.txt", async () => "first");
  fireEvent.drop(input, { dataTransfer: { files: [first, first] } });
  expect(screen.getByRole("alert").textContent).toContain("Choose one file");
  expect(
    (screen.getByLabelText("Import content") as HTMLTextAreaElement).value,
  ).toBe("");
  fireEvent.change(input, {
    target: { files: [file("large.txt", async () => "large", 1048577)] },
  });
  expect(screen.getByRole("alert").textContent).toContain("File exceeds 1 MiB");
  expect(screen.getByRole("status").textContent).toBe("No file selected");
});

test("file read failure is visible and a new selection recovers", async () => {
  render(<ImportFile />);
  const input = screen.getByLabelText("Targets file");
  fireEvent.change(input, {
    target: {
      files: [
        file("unreadable.txt", async () => {
          throw new Error("read failed");
        }),
      ],
    },
  });
  await screen.findByRole("alert");
  expect(screen.getByRole("alert").textContent).toContain("Could not read");
  expect(
    (screen.getByLabelText("Import content") as HTMLTextAreaElement).value,
  ).toBe("");
  fireEvent.change(input, {
    target: { files: [file("targets.txt", async () => "example.com:443")] },
  });
  await screen.findByText("targets.txt");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(
    (screen.getByLabelText("Import content") as HTMLTextAreaElement).value,
  ).toBe("example.com:443");
});

test("a slower old read cannot replace a newer selected file", async () => {
  render(<ImportFile />);
  let finish!: (text: string) => void;
  const slow = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const input = screen.getByLabelText("Targets file");
  fireEvent.change(input, { target: { files: [file("old.txt", () => slow)] } });
  fireEvent.change(input, {
    target: { files: [file("new.txt", async () => "example.net:80")] },
  });
  await screen.findByText("new.txt");
  await act(async () => {
    finish("example.com:443");
  });
  expect(screen.getByRole("status").textContent).toBe("new.txt");
  expect(
    (screen.getByLabelText("Import content") as HTMLTextAreaElement).value,
  ).toBe("example.net:80");
});

test("canceling the chooser keeps the selected content", async () => {
  render(<ImportFile />);
  const input = screen.getByLabelText("Targets file");
  fireEvent.change(input, {
    target: { files: [file("targets.txt", async () => "example.com:443")] },
  });
  await screen.findByText("targets.txt");
  fireEvent.change(input, { target: { files: [] } });
  expect(screen.getByRole("status").textContent).toBe("targets.txt");
  expect(
    (screen.getByLabelText("Import content") as HTMLTextAreaElement).value,
  ).toBe("example.com:443");
});

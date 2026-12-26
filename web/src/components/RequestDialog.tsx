import { useState } from "react";
import { Check, Copy, SlidersHorizontal } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type FileNode, type RequestOptions, type UploadRequest } from "@/lib/api";
import { LIFETIMES, useCopyLink } from "@/lib/links";
import { requestState } from "@/lib/requests";
import { formatBytes } from "@/lib/utils";
import { Option } from "@/components/LinkDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

const MB = 1024 ** 2;
const SIZES = [10 * MB, 100 * MB, 1024 * MB, 5 * 1024 * MB, 20 * 1024 * MB, 100 * 1024 * MB];
const MAX_FILES = 10_000;

/**
 * RequestDialog makes an upload request for a folder and shows its address, or
 * changes one.
 */
export function RequestDialog({ folder, request, onClose, onSaved }: {
  onClose: () => void; onSaved?: () => void;
} & ({ folder: FileNode; request?: undefined } | { request: UploadRequest; folder?: undefined })) {
  const [title, setTitle] = useState(request?.title ?? "");
  const [message, setMessage] = useState(request?.message ?? "");
  const [hours, setHours] = useState(request ? "keep" : "168");
  const [more, setMore] = useState(!!request);
  const [files, setFiles] = useState(String(request?.max_files ?? 50));
  const [bytes, setBytes] = useState(String(request?.max_file_bytes ?? 1024 * MB));
  const [types, setTypes] = useState(request?.allowed_ext.join(", ") ?? "");
  const [review, setReview] = useState(request?.require_review ?? true);
  const [protect, setProtect] = useState(request?.has_password ?? false);
  const [password, setPassword] = useState("");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const [made, setMade] = useState<UploadRequest | null>(null);
  const { copied, copy } = useCopyLink();

  /** What to send, or what's missing. */
  function options(): RequestOptions | string {
    if (!title.trim()) return "Say what you need, so that people know what to send.";
    const n = Number(files);
    if (!Number.isInteger(n) || n < 1 || n > MAX_FILES) return `Enter how many files, from 1 to ${MAX_FILES.toLocaleString()}.`;
    const ext = types.split(/[\s,;]+/).map((t) => t.replace(/^\*?\./, "").toLowerCase()).filter(Boolean);
    if (ext.some((t) => !/^[a-z0-9]{1,20}$/.test(t))) return "File types are endings like pdf or jpg, with commas between them.";
    const o: RequestOptions = {
      title: title.trim(), message: message.trim(), max_files: n, max_file_bytes: Number(bytes), allowed_ext: ext, require_review: review,
    };
    if (hours !== "keep") o.expires_in_hours = Number(hours);
    if (!protect) o.password = "";
    else if (password) {
      const length = new TextEncoder().encode(password).length;
      if (length < 4) return "The password needs at least 4 characters.";
      if (length > 72) return "The password is too long.";
      o.password = password;
    } else if (!request?.has_password) return "Enter a password, or untick it.";
    return o;
  }

  async function save() {
    const o = options();
    if (typeof o === "string") return setProblem(o);
    setBusy(true);
    try {
      if (request) {
        await api.changeUploadRequest(request.id, o);
        toast.success("Request changed");
        onSaved?.();
        onClose();
      } else {
        setMade(await api.createUploadRequest(folder.id, o));
      }
    } catch (e) {
      setProblem(e instanceof ApiError ? e.message : "Could not save the request");
    }
    setBusy(false);
  }

  if (made) {
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()}>
        <DialogContent className="max-w-md">
          <DialogHeader className="pr-6">
            <DialogTitle>Send this link</DialogTitle>
            <DialogDescription>
              Whoever has it can send files into “{folder?.name}”. They don’t see what’s in it.
              {made.has_password && " They need the password too."}
            </DialogDescription>
          </DialogHeader>
          <div className="flex gap-2">
            <Input readOnly aria-label="Link" value={made.url} onFocus={(e) => e.target.select()} />
            <Button onClick={() => copy(made)}>{copied === made.id ? <Check /> : <Copy />}{copied === made.id ? "Copied" : "Copy"}</Button>
          </div>
          <p className="text-sm text-muted-foreground">
            {made.require_review ? "What arrives waits for you under Upload requests." : "What arrives goes straight into the folder."}
          </p>
          <DialogFooter><Button variant="outline" onClick={onClose}>Done</Button></DialogFooter>
        </DialogContent>
      </Dialog>
    );
  }

  const sizes = SIZES.includes(Number(bytes)) ? SIZES : [...SIZES, Number(bytes)].sort((a, b) => a - b);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-md">
        <DialogHeader className="pr-6">
          <DialogTitle className="leading-snug [overflow-wrap:anywhere]">{request ? "Change the request" : `Request files for “${folder.name}”`}</DialogTitle>
          <DialogDescription>{request ? "The address stays the same." : "You get a link where people can send files without an account."}</DialogDescription>
        </DialogHeader>
        <form id="request-form" noValidate className="min-w-0 space-y-4" onChange={() => setProblem("")} onSubmit={(e) => { e.preventDefault(); void save(); }}>
          <div className="space-y-2">
            <Label htmlFor="request-title">What do you need?</Label>
            <Input id="request-title" maxLength={100} placeholder="Photos from the wedding" value={title} onChange={(e) => setTitle(e.target.value)} />
          </div>
          <div className="space-y-2">
            <Label htmlFor="request-message">Message <span className="font-normal text-muted-foreground">(optional)</span></Label>
            <textarea
              id="request-message" rows={2} maxLength={1000} value={message} onChange={(e) => setMessage(e.target.value)}
              className="flex w-full rounded-md border border-input bg-transparent px-3 py-2 text-base shadow-sm placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring md:text-sm"
            />
          </div>
          <div className="space-y-2">
            <Label id="request-time">How long it’s open</Label>
            <Select value={hours} onValueChange={setHours}>
              <SelectTrigger aria-labelledby="request-time"><SelectValue /></SelectTrigger>
              <SelectContent>
                {request && <SelectItem value="keep">{requestState({ ...request, status: request.status === "expired" ? "expired" : "working" })}</SelectItem>}
                {LIFETIMES.filter((l) => !request || l.hours > 0 || request.expires_at).map((l) => (
                  <SelectItem key={l.hours} value={String(l.hours)}>
                    {l.hours === 0 ? "Until I close it" : request ? `${l.label} from now` : l.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <Option id="request-review" label="Let me review files before they’re added" checked={review} onChange={setReview} />
          {!request && (
            <Button
              type="button" variant="ghost" size="sm" className="-ml-2 h-10 text-muted-foreground sm:h-8" aria-expanded={more}
              onClick={() => setMore(!more)}
            >
              <SlidersHorizontal className="h-4 w-4" />
              Limits, file types and password
            </Button>
          )}
          {more && (
            <div className="space-y-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="request-files">Number of files</Label>
                  <Input id="request-files" type="number" inputMode="numeric" min={1} max={MAX_FILES} value={files} onChange={(e) => setFiles(e.target.value)}
                    aria-describedby={request ? "request-received" : undefined} />
                  {request && <p id="request-received" className="text-xs text-muted-foreground">In total. {request.received} came so far.</p>}
                </div>
                <div className="space-y-2">
                  <Label id="request-size">Largest file</Label>
                  <Select value={bytes} onValueChange={setBytes}>
                    <SelectTrigger aria-labelledby="request-size"><SelectValue /></SelectTrigger>
                    <SelectContent>{sizes.map((n) => <SelectItem key={n} value={String(n)}>{formatBytes(n)}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="request-types">File types <span className="font-normal text-muted-foreground">(empty for any)</span></Label>
                <Input id="request-types" placeholder="pdf, jpg" autoCapitalize="none" spellCheck={false} value={types} onChange={(e) => setTypes(e.target.value)} />
              </div>
              <Option id="request-protect" label="Ask for a password" checked={protect} onChange={setProtect}>
                <Input
                  aria-label="Password" type="text" autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={72}
                  placeholder={request?.has_password ? "Leave empty to keep the current one" : "At least 4 characters"}
                  value={password} onChange={(e) => setPassword(e.target.value)}
                />
                <p className="text-xs text-muted-foreground">Send it separately. It can’t be shown again later.</p>
              </Option>
            </div>
          )}
          {problem && <p role="alert" className="text-sm text-destructive">{problem}</p>}
        </form>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button type="submit" form="request-form" disabled={busy}>{busy ? "Saving…" : request ? "Save" : "Create link"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

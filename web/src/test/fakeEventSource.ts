// jsdom has no EventSource. Tests drive this one by hand; until they do, every
// stream stays silent.
export class FakeEventSource extends EventTarget {
  static instances: FakeEventSource[] = [];

  readonly url: string;
  closed = false;
  onerror: ((event: Event) => void) | null = null;

  constructor(url: string) {
    super();
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  static latest(url?: string): FakeEventSource {
    const matching = FakeEventSource.instances.filter(
      (s) => url === undefined || s.url === url,
    );
    if (matching.length === 0) {
      throw new Error(`no EventSource was opened for ${url ?? "any URL"}`);
    }
    return matching[matching.length - 1];
  }

  close() {
    this.closed = true;
  }

  emit(type: string, data: unknown) {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
  }

  fail() {
    this.onerror?.(new Event("error"));
  }
}

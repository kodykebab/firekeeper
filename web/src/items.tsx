import { Summary, type Workload, WorkloadKind } from "./gen/firekeeper/v1/common_pb";
import bell from "./art/bell.webp";
import blueFlask from "./art/blue-flask.webp";
import book from "./art/book.webp";
import brokenSword from "./art/broken-sword.webp";
import flask from "./art/flask.webp";
import hammer from "./art/hammer.webp";
import key from "./art/key.webp";
import lantern from "./art/lantern.webp";
import ring from "./art/ring.webp";
import scroll from "./art/scroll.webp";
import shield from "./art/shield.webp";
import sword from "./art/sword.webp";
import urn from "./art/urn.webp";
import { broken } from "./status";

interface Item {
  picture: string;
  kind: string;
  /** Words about the item. They never claim anything about the workload. */
  tale: string;
}

const items: [RegExp, Item][] = [
  [/postgres|mysql|mariadb|mongo|influx|clickhouse|cockroach/, { picture: flask, kind: "Database", tale: "Drink from it as you need, and keep a copy of what is inside." }],
  [/redis|valkey|memcached|dragonfly/, { picture: ring, kind: "Cache", tale: "A small ring, easily lost and as easily made again." }],
  [/caddy|nginx|traefik|haproxy|envoy/, { picture: shield, kind: "Proxy", tale: "A shield is judged by what never got through." }],
  [/prometheus|grafana|loki|netdata|exporter/, { picture: lantern, kind: "Monitoring", tale: "Carry it into dark places." }],
  [/ntfy|gotify|alert|uptime/, { picture: bell, kind: "Alerts", tale: "While it is quiet, there is nothing to hear." }],
  [/auth|keycloak|vault|warden/, { picture: key, kind: "Access", tale: "One key for many doors. Keep it close." }],
  [/backup|restic|borg|syncthing/, { picture: blueFlask, kind: "Copies", tale: "Cold to the touch. It gives back what was lost." }],
  [/smtp|mail|postfix/, { picture: scroll, kind: "Mail", tale: "Words carried far by those who never read them." }],
  [/wiki|notes|docs|memo|paperless|book/, { picture: book, kind: "Writings", tale: "What this house remembers is written here." }],
];

const machine: Item = { picture: urn, kind: "Virtual machine", tale: "A vessel with a whole world inside." };
const task: Item = { picture: hammer, kind: "Task", tale: "It strikes at its hour, then rests." };
const app: Item = { picture: sword, kind: "App", tale: "A common blade, and the one most often drawn." };

/** Every workload is an item. Its kind and the name of its image choose which one. */
export function itemOf(workload: Workload): Item {
  const found = workload.kind === WorkloadKind.VM ? machine : workload.task ? task : (items.find(([images]) => images.test(workload.image))?.[1] ?? app);
  return broken(workload) && found === app ? { ...app, picture: brokenSword } : found;
}

const faded = [Summary.ASLEEP, Summary.STOPPED, Summary.UNKNOWN];

export function ItemPicture({ workload }: { workload: Workload }) {
  return <img className={faded.includes(workload.summary) ? "item item--faded" : "item"} src={itemOf(workload).picture} alt="" />;
}
